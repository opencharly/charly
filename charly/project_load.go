package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// loadedProject is a project and every project it reaches, parsed and linked. A node is known through the
// whole load by its identity after the namespace that reaches its project.
type loadedProject struct {
	*projectRegistry
	*projectLink
	Digest spec.Digest // of every document and schema of the load, and of the revs of its plugins (D-LOAD-4)
	revs   bool        // whether each of those plugins has a rev

	ask     kindCall
	asked   atomic.Bool // whether a kind asked core for anything while it judged this load
	refs    map[*linkedNode]spec.Ref
	named   map[spec.Ref]*linkedNode
	unknown map[any][]error // by node and by document, the words it writes that no plugin serves

	values sharedWork[*linkedNode, spec.Resolved]
}

// kindCall sends the method of a kind to the plugin that serves it, and reads its answer into out.
type kindCall func(ctx context.Context, p servingPlugin, method, kind string, identity spec.Ref, in, out any) error

// load parses and links the project r registers, with the `default:` of the local document as the least
// specific step an author writes (D-DEF-3).
func (r *projectRegistry) load(local string, ask kindCall) (*loadedProject, error) {
	step, kinds, serve, lost, unread := r.hostDefault(local)
	if err := errors.Join(r.parse(), unread); err != nil {
		return nil, err
	}
	l, err := r.link(step)
	if err != nil {
		return nil, err
	}
	l.localFile, l.localKinds = local, kinds
	p := &loadedProject{
		projectRegistry: r, projectLink: l, ask: ask,
		refs: map[*linkedNode]spec.Ref{}, named: map[spec.Ref]*linkedNode{},
		unknown: map[any][]error{},
	}
	scopes := map[*project]*projectScope{}
	for _, s := range r.Scopes {
		scopes[s.Project] = s
	}
	builtins := r.builtins()
	for _, n := range l.all {
		s := scopes[n.Project]
		name := spec.Ref(strings.Join(append(namesOf(scopes[n.home()].Namespace), n.Identity), "."))
		p.refs[n], p.named[name] = name, n
		for _, w := range n.Project.kinds.nodeWords(n.documentNode) {
			plugin, err := resolveUse(s.Words, builtins, n.File, w)
			if err != nil {
				p.unknown[n] = append(p.unknown[n], err)
			}
			if w.Class == "kind" {
				n.Plugin = plugin
			}
		}
	}
	for _, s := range r.Scopes {
		for _, doc := range s.Project.Docs {
			for _, w := range s.Project.kinds.directiveWords(doc) {
				if _, err := resolveUse(s.Words, builtins, doc.File, w); err != nil {
					p.unknown[doc] = append(p.unknown[doc], err)
				}
			}
		}
	}
	p.unknown[step] = lost
	p.Digest, p.revs, err = r.digest(step, serve)
	return p, err
}

// hostDefault is the `default:` of the local document as a step of this load, nil when the host has none, what its words
// are, the plugins that serve them, and the errors of those that none serves. The host writes them and no project does, so they
// resolve and are judged by what the host declares (D-PLUG-5). A word that a project does not serve joins that project's
// schema, because its nodes get what the step says.
func (r *projectRegistry) hostDefault(file string) (step *yaml.Node, kinds kindTable, serve []servingPlugin, lost []error, err error) {
	if r.Scopes[0].Project.Key == file {
		return nil, kinds, nil, nil, nil // it is the project, and its `default:` is one of its own
	}
	if step, err = localDefault(file); step == nil {
		return nil, kinds, nil, nil, err
	}
	host, err := r.host(file)
	if err != nil {
		return nil, kinds, nil, nil, err
	}
	scope, builtins := host.Scopes[0].Words, host.builtins()
	plugins := scope.schemaPlugins(builtins)
	schema, err := composeDocumentSchema(plugins)
	if err != nil {
		return nil, kinds, nil, nil, err
	}
	written := parsedDocument{File: file, Directives: map[string]*yaml.Node{"default": step}}
	if err := written.judge(schema.Kinds); err != nil {
		return nil, kinds, nil, nil, err
	}
	words := map[spec.Key]bool{}
	for _, w := range schema.Kinds.directiveWords(&written) {
		if p, err := resolveUse(scope, builtins, file, w); err != nil {
			lost = append(lost, err)
		} else {
			serve, words[wordKey(w)] = append(serve, p), true
		}
	}
	for _, s := range r.Scopes {
		s.guests = s.Words.guests(r.builtins(), plugins, words)
	}
	return step, schema.Kinds, serve, lost, nil
}

// guests are the plugins of the host that define those of words which nothing in the scope s serves.
func (s wordScope) guests(builtin []servingPlugin, host []wordPlugin, words map[spec.Key]bool) []wordPlugin {
	guests := slices.Clone(host)
	for i, p := range host {
		guests[i].Keys = slices.DeleteFunc(slices.Clone(p.Keys), func(word spec.Key) bool {
			_, err := resolveWord(s, builtin, word)
			return !words[word] || !errors.Is(err, errUnserved)
		})
	}
	return guests
}

// localDefault is the `default:` of the local document as it is written, nil when the host has none.
func localDefault(file string) (*yaml.Node, error) {
	local, err := localProject(file)
	if err != nil {
		return nil, err
	}
	for _, f := range local.Files {
		document, err := readYAML(file, f.Data)
		if err != nil {
			return nil, err
		}
		if len(document.Content) == 0 {
			continue
		}
		if step := field(document.Content[0], "default"); step != nil {
			return step, nil
		}
	}
	return nil, nil
}

// digest names what a load is read from (D-LOAD-4): its documents and schemas, the repository files its nodes
// name, the revs of its plugin closure and those of the plugins its words and the host's use. It says whether each plugin has
// one: that of a working tree has not.
func (r *projectRegistry) digest(local *yaml.Node, host []servingPlugin) (digest spec.Digest, revs bool, err error) {
	h := sha256.New()
	add := func(parts ...string) {
		for _, part := range parts {
			fmt.Fprintf(h, "%d:%s", len(part), part)
		}
	}
	plugins := map[string]bool{}
	for _, p := range slices.Concat(r.Reached, host) {
		plugins[p.Key] = true
	}
	for _, s := range r.Scopes {
		add(s.Project.Key, string(s.Project.kinds.digest[:]))
		for _, f := range s.Project.Files {
			add(f.Name, string(f.Data))
		}
		for _, name := range s.Project.namedFiles() {
			addFile(add, s.Project.Dir, name)
		}
		for _, doc := range s.Project.Words {
			for _, w := range doc.Words {
				if p, err := resolveWord(s.Words, r.builtins(), wordKey(w)); err == nil {
					plugins[p.Key] = true
				}
			}
		}
	}
	add(slices.Sorted(maps.Keys(plugins))...)
	if local != nil {
		var value any // yaml.Marshal takes the tags from the nodes it writes, and the rules read them
		if err := local.Decode(&value); err != nil {
			return "", false, err
		}
		written, err := yaml.Marshal(value)
		if err != nil {
			return "", false, err
		}
		add(string(written))
	}
	revs = !slices.ContainsFunc(slices.Collect(maps.Keys(plugins)), func(key string) bool { return !atRev.MatchString(key) })
	return spec.Digest(fmt.Sprintf("sha256:%x", h.Sum(nil))), revs, nil
}

// validateKept validates the load, unless the store has it as valid already (D-LOAD-4).
func (p *loadedProject) validateKept(ctx context.Context) error {
	store, err := storekit.Open()
	if err != nil {
		return err
	}
	return p.validate(ctx, store)
}

// validate judges every node by its schema and has its kind judge it by the rules a schema cannot state,
// and reports all they find together (DESIGN's heading "Validation"). What the kinds say of a load is kept in
// store, for the next load with the same documents, schemas and revs of plugins (D-LOAD-4). Two loads are put to
// their kinds each time: one with a plugin of a working tree, for no rev says what that plugin is, and one whose kinds
// asked core for anything, for the digest does not have what core answered, such as a node of another load.
func (p *loadedProject) validate(ctx context.Context, store *storekit.Store) error {
	ctx = context.WithValue(ctx, validatingKey{}, append(slices.Clone(loadsInValidation(ctx)), p))
	var errs []error
	for _, s := range p.Scopes {
		for _, doc := range s.Project.Docs {
			// Without the plugin of a word, the composed schema does not say what may stand there.
			if unknown := p.unknown[doc]; unknown != nil {
				errs = append(errs, unknown...)
				continue
			}
			errs = append(errs, doc.judge(s.Project.kinds))
		}
	}
	errs = append(errs, p.unknown[p.local]...)
	judged, named := map[*linkedNode]bool{}, true
	nodes := map[string]spec.KindNode{}
	for _, n := range p.Order {
		body, err := n.body()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		nodes[string(p.refs[n])] = p.kindNode(n, body.Value)
		if err := n.judgeName(); err != nil {
			errs, named = append(errs, err), false
		}
		if unknown := p.unknown[n]; unknown != nil {
			errs = append(errs, unknown...)
			continue
		}
		if err := n.judge(); err != nil {
			errs = append(errs, err)
			continue
		}
		judged[n] = true
	}
	errs = append(errs, p.rules()...)
	if !named {
		return errors.Join(errs...) // no kind can be told of a node by a name that is none
	}
	if !p.revs {
		store = nil
	}
	var verdict *loadVerdict
	if store != nil && errors.Join(errs...) == nil {
		var err error
		if verdict, err = recalled(store, p.Digest); err != nil {
			return err
		}
	}
	if verdict == nil {
		said, err := p.askKinds(ctx, judged, nodes)
		if err := errors.Join(append(errs, err)...); err != nil {
			said.print()
			return err
		}
		if verdict = &said; store != nil && !p.asked.Load() {
			if err := record(store, p.Digest, said); err != nil {
				return err
			}
		}
	}
	verdict.print()
	return nil
}

func (v loadVerdict) print() {
	for _, warning := range v.Warning {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
}

// askKinds has the kind of every node judge it. A kind is asked about no node whose body, or that of a node it
// references, the schema refuses; it is told of every other node all the same, since a rule over the load is
// wrong about a node it does not know of.
func (p *loadedProject) askKinds(ctx context.Context, judged map[*linkedNode]bool, nodes map[string]spec.KindNode) (loadVerdict, error) {
	verdict := loadVerdict{Warning: []string{}}
	var errs []error
	stacks := map[string][]spec.Ref{}
	for _, n := range p.Order {
		if n.kind() == "box" {
			stacks[string(p.refs[n])] = p.composes(n)
		}
	}
	for _, n := range p.Order {
		broken := slices.ContainsFunc(n.Refs, func(ref nodeReference) bool { return !judged[ref.To] })
		if broken || !judged[n] || n.Plugin.Key == "" {
			continue
		}
		own := nodes[string(p.refs[n])]
		in := spec.ValidateInput{
			Identity: p.refs[n], Body: own.Body, Reference: own.Reference, Repo_root: spec.Directory(n.Project.Dir),
			Node: maps.Clone(nodes), Stack: stacks,
		}
		delete(in.Node, string(p.refs[n]))
		var out spec.ValidateOutput
		if err := p.ask(ctx, n.Plugin, opValidate, n.Kind, p.refs[n], in, &out); err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", n.at(), p.refs[n], err))
			continue
		}
		for _, d := range out.Diagnostic {
			said := fmt.Errorf("%s: %s: %s", n.at(), p.refs[n], callerror.DiagnosticText(d))
			if d.Severity == "warning" {
				verdict.Warning = append(verdict.Warning, said.Error())
				continue
			}
			errs = append(errs, said)
		}
	}
	return verdict, errors.Join(errs...)
}

// kindNode is a node as the rule of another one sees it: it names no directory, for a rule opens files of its
// own node only (D-ROLE-8, D-PROTO-13).
func (p *loadedProject) kindNode(n *linkedNode, body spec.Opaque) spec.KindNode {
	references := map[string]spec.Ref{}
	for _, ref := range n.Refs {
		references[ref.Name] = p.refs[ref.To]
	}
	return spec.KindNode{
		Identity: spec.Ref(n.Identity), Kind: n.word(), Body: body, Reference: references,
		Image_registry: p.registryOf(n.Project),
	}
}

// composes is the stack of a box less the box itself: the boxes it is from, the candies it requires and
// those written inside it, each before what is installed on it (D-CANDY-2).
func (p *loadedProject) composes(box *linkedNode) []spec.Ref {
	refs := []spec.Ref{}
	for _, n := range p.stacks[box] {
		if n.linkedNode != box {
			refs = append(refs, p.refs[n.linkedNode])
		}
	}
	return refs
}

// body is the body of a node as its kind receives it, its defaults applied, with its digest.
func (n *linkedNode) body() (spec.Resolved, error) {
	written, err := plain(n.Resolved)
	if err != nil {
		return spec.Resolved{}, fmt.Errorf("%s: %s: %w", n.at(), n.Identity, err)
	}
	if written, err = n.completed(written); err != nil {
		return spec.Resolved{}, fmt.Errorf("%s: %s: %w", n.at(), n.Identity, err)
	}
	value, _ := written.(map[string]any)
	data, err := json.Marshal(value)
	if err != nil {
		return spec.Resolved{}, fmt.Errorf("%s: %s: %w", n.at(), n.Identity, err)
	}
	return spec.Resolved{Kind: n.word(), Digest: spec.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256(data))), Value: value}, nil
}

// plain is a written value as JSON has it. A date is the text its author wrote.
func plain(n *yaml.Node) (any, error) {
	n = resolved(n)
	switch n.Kind {
	case yaml.MappingNode:
		out := map[string]any{}
		for key, value := range entries(n) {
			v, err := plain(value)
			if err != nil {
				return nil, err
			}
			out[key.Value] = v
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, element := range n.Content {
			var err error
			if out[i], err = plain(element); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	if n.ShortTag() == "!!timestamp" {
		return n.Value, nil
	}
	var v any
	err := n.Decode(&v)
	return v, err
}

// value is the resolved value of the node a reference of the load names: what its kind makes of its body and
// of the resolved values it references (DESIGN's heading "Resolution"). Each node is resolved once.
func (p *loadedProject) value(ctx context.Context, ref spec.Ref) (spec.Resolved, error) {
	n := p.named[ref]
	if n == nil {
		known := slices.Collect(maps.Keys(p.named))
		names := map[string]bool{}
		for _, name := range known {
			names[string(name)] = true
		}
		return spec.Resolved{}, fmt.Errorf("no node is named %q%s", ref, nearest(string(ref), names))
	}
	return p.resolveNode(ctx, n)
}

func (p *loadedProject) resolveNode(ctx context.Context, n *linkedNode) (spec.Resolved, error) {
	return p.values.get(ctx, n, func(ctx context.Context) (spec.Resolved, error) {
		return p.askValue(context.WithValue(ctx, resolvingKey{}, true), n)
	})
}

// resolvingKey marks the context in which a kind resolves a node, and that of each call made for it.
type resolvingKey struct{}

// whileResolving says whether ctx belongs to the resolution of a node.
func whileResolving(ctx context.Context) bool { return ctx.Value(resolvingKey{}) != nil }

// nodeInput is what core derives of a node for a method that is about it: its body, and the resolved value of each
// node it references (D-ROLE-7).
func (p *loadedProject) nodeInput(ctx context.Context, n *linkedNode) (spec.NodeInput, error) {
	body, err := n.body()
	if err != nil {
		return spec.NodeInput{}, err
	}
	in := spec.NodeInput{Identity: p.refs[n], Body: body.Value, Reference: map[string]spec.Resolved{}}
	for _, ref := range n.Refs {
		if in.Reference[ref.Name], err = p.resolveNode(ctx, ref.To); err != nil {
			return spec.NodeInput{}, err
		}
	}
	return in, nil
}

func (p *loadedProject) askValue(ctx context.Context, n *linkedNode) (spec.Resolved, error) {
	in, err := p.nodeInput(ctx, n)
	if err != nil {
		return spec.Resolved{}, err
	}
	var out spec.ResolveOutput
	if err := p.ask(ctx, n.Plugin, opResolve, n.Kind, p.refs[n], in, &out); err != nil {
		return spec.Resolved{}, fmt.Errorf("%s: %s: %w", n.at(), p.refs[n], err)
	}
	return spec.Resolved{Kind: n.word(), Digest: out.Digest, Value: out.Value}, nil
}
