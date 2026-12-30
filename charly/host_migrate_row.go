package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/sdk/yamledit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// writtenNode is a node as the documents of its project have it, whether or not the project loads.
type writtenNode struct {
	*documentNode
	Identity spec.Ref
	Refs     map[string]spec.Ref // the nodes it names
	File     int                 // the document it stands in, of the files of its project
}

// writtenProject is a project with the nodes that could be read of its documents, and why there may be more.
type writtenProject struct {
	*projectRegistry
	Nodes  []*writtenNode
	Unread error
}

// asksKind asks the plugin of a kind for a method, as askKind does.
type asksKind func(ctx context.Context, p servingPlugin, method, kind string, identity spec.Ref, in, out any) error

// hostMigrateRow answers a plugin's request to bring a node to the present form of its kind (D-ROLE-10, D-SCH-13): the
// newest release of the kind's plugin says what it is, and core writes it into the documents. They need not load, for a
// field that a kind has no more is what a migration takes away.
func hostMigrateRow(ctx context.Context, key string, payload, headerJSON []byte) ([]byte, error) {
	call, err := servedCall(ctx, opMigrate, headerJSON)
	if err != nil {
		return nil, err
	}
	if err := hostsvc.CheckCallerRequest(opMigrate, payload); err != nil {
		return nil, err
	}
	var about spec.NodeRequest
	if err := json.Unmarshal(payload, &about); err != nil {
		return nil, callerror.Errorf("invalid", "%s: %s", opMigrate, err)
	}
	if whileResolving(call.Context) || len(loadsInValidation(call.Context)) > 0 {
		return nil, callerror.Errorf("unmet", "%s of %q: a node is being resolved or validated, and a document is changed after that (D-ROLE-8)", opMigrate, about.Identity)
	}
	ctx, end := call.within(ctx)
	defer end()
	src := gitRepoSource(ctx)
	p, n, err := writtenNodeOfCall(ctx, src, about.Identity)
	if err != nil {
		return nil, err
	}
	if key != string(ClassKind)+":"+string(n.word()) {
		return nil, callerror.Errorf("invalid", "%s: %q is of the kind %s, not %s (D-ROLE-7)", opMigrate, n.Identity, n.word(), key)
	}
	out, edited, err := p.migrated(ctx, n, src, askKind)
	if err != nil {
		return nil, fmt.Errorf("%s of %q: %w", opMigrate, n.Identity, err)
	}
	if err := replaceDocuments(ctx, p.lock(), edited...); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// writtenNodeOfCall finds a node of the call (D-ROLE-9) in the documents as they are written.
func writtenNodeOfCall(ctx context.Context, src repoSource, identity spec.Ref) (*writtenProject, *writtenNode, error) {
	var unread []error
	for _, open := range []func(context.Context, repoSource) (*writtenProject, error){projectAsWritten, localDocumentAsWritten} {
		p, err := open(ctx, src)
		if err != nil {
			return nil, nil, callerror.Errorf("unmet", "%s of %q: %s", opMigrate, identity, err)
		}
		if p == nil {
			continue
		}
		if at := p.at(identity); at >= 0 {
			return p, p.Nodes[at], nil
		}
		unread = append(unread, p.Unread)
	}
	if err := errors.Join(unread...); err != nil {
		return nil, nil, callerror.Errorf("unmet", "%s: no document that could be read has %q, and of others there is an error:\n%s", opMigrate, identity, err)
	}
	return nil, nil, callerror.Errorf("not_found", "%s of %q: it is no node of the call (D-ROLE-9)", opMigrate, identity)
}

// projectAsWritten is the project of the call, or nothing outside one.
func projectAsWritten(ctx context.Context, src repoSource) (*writtenProject, error) {
	root, err := projectRoot(projectOf(ctx).dir)
	if err != nil || root == "" {
		return nil, err
	}
	r, unread, err := openWhatReads(root, builtinPlugins, src, fetchProject(ctx))
	if err != nil {
		return nil, err
	}
	return asWritten(r, unread)
}

// localDocumentAsWritten is the local document, or nothing on a host without one.
func localDocumentAsWritten(ctx context.Context, src repoSource) (*writtenProject, error) {
	file, err := localDocument()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	root, unread := readProjectDocument(file, data, src, fetchProject(ctx))
	if root == nil {
		return nil, unread
	}
	r, lost := registerProjects(root, builtinPlugins, src)
	return asWritten(r, errors.Join(unread, lost))
}

// asWritten reads the nodes of the root project of r, by the schemas that compose.
func asWritten(r *projectRegistry, unread error) (*writtenProject, error) {
	scope := r.Scopes[0]
	schema, _, err := schemaOfWhatComposes(scope.Words.schemaPlugins(r.builtins()))
	if err != nil {
		return nil, err
	}
	p := &writtenProject{projectRegistry: r, Unread: errors.Join(unread, scope.Project.parse(schema))}
	var add func(n *documentNode, within string, file int)
	add = func(n *documentNode, within string, file int) {
		w := &writtenNode{documentNode: n, Identity: spec.Ref(within + n.Name), Refs: map[string]spec.Ref{}, File: file}
		schemaWalk{table: schema.Kinds, reference: func(ref *yaml.Node, _ []string) { w.Refs[ref.Value] = spec.Ref(ref.Value) }}.mapping(n.Body, n.forms)
		p.Nodes = append(p.Nodes, w)
		for _, placed := range slices.Concat(n.Inner, n.Beside) {
			add(placed, string(w.Identity)+".", file)
		}
	}
	for file, doc := range scope.Project.Docs {
		for _, n := range doc.Nodes {
			add(n, "", file)
		}
	}
	return p, nil
}

func (p *writtenProject) at(identity spec.Ref) int {
	return slices.IndexFunc(p.Nodes, func(n *writtenNode) bool { return n.Identity == identity })
}

// file is the path of a document of p.
func (p *writtenProject) file(i int) string {
	of := p.Scopes[0].Project
	return filepath.Join(of.Dir, of.Files[i].Name)
}

// lock is held while documents of p are written: the local document has the one of its store (D-PROTO-19).
func (p *writtenProject) lock() string {
	if of := p.Scopes[0].Project; of.Key == p.file(0) {
		return "local_document"
	}
	return "document"
}

// migrated is the answer of the newest release of the plugin that serves the kind of n, and the documents with it.
func (p *writtenProject) migrated(ctx context.Context, n *writtenNode, src repoSource, ask asksKind) (out spec.MigrateOutput, edited []newDocument, err error) {
	plugin, err := p.newest(n.Kind, src)
	if err != nil {
		return out, nil, err
	}
	in := spec.MigrateInput{Identity: n.Identity, Referrer: []spec.KindNode{}}
	if in.Body, err = n.body(); err != nil {
		return out, nil, err
	}
	for _, other := range p.Nodes {
		if _, names := other.Refs[string(n.Identity)]; !names || other == n {
			continue
		}
		body, err := other.body()
		if err != nil {
			return out, nil, err
		}
		in.Referrer = append(in.Referrer, spec.KindNode{Identity: other.Identity, Kind: other.word(), Body: body, Reference: other.Refs})
	}
	if err := ask(ctx, plugin, opMigrate, n.Kind, n.Identity, in, &out); err != nil {
		return out, nil, err
	}
	if out.Body == nil { // the kind was not asked
		return spec.MigrateOutput{Body: in.Body, Change: []spec.Text{}, Absorb: []spec.Ref{}}, nil, nil
	}
	gone, err := p.absorbed(n, in.Referrer, out.Absorb)
	if err != nil {
		return out, nil, err
	}
	for i, f := range p.Scopes[0].Project.Files {
		if i != n.File && !slices.ContainsFunc(gone, func(g *writtenNode) bool { return g.File == i }) {
			continue
		}
		var meant any
		data, err := yamledit.Edit(f.Data, func(top *yaml.Node) (err error) {
			if meant, err = plain(top); err != nil {
				return err
			}
			for _, g := range gone {
				if g.File == i {
					m, at, path := keyAt(top, g.Key)
					m.Content = slices.Delete(m.Content, at, at+2)
					remove(meant.(map[string]any), path)
				}
			}
			if i != n.File {
				return nil
			}
			return n.write(top, meant.(map[string]any), out.Body)
		})
		if err != nil {
			return out, nil, fmt.Errorf("%s: %w", p.file(i), err)
		}
		if err := says(p.file(i), data, meant); err != nil {
			return out, nil, err
		}
		lost, err := yamledit.LostComments(f.Data, data)
		if err != nil {
			return out, nil, err
		}
		for _, line := range lost {
			out.Change = append(out.Change, spec.Text(fmt.Sprintf("%s: the comment %q is gone with what it stood at", f.Name, line)))
		}
		if string(data) != string(f.Data) {
			edited = append(edited, newDocument{File: p.file(i), Read: spec.Digest(contentDigest(f.Data)), Data: data})
		}
	}
	return out, edited, nil
}

// newest is the newest release of the plugin that serves a kind in p (D-SCH-13). One that p has as a candy of its own is
// at its newest already.
func (p *writtenProject) newest(kind string, src repoSource) (servingPlugin, error) {
	word := wordKey(spec.WordUse{Class: string(ClassKind), Word: spec.Word(kind)})
	now, err := p.serving(word)
	if err != nil {
		return now, fmt.Errorf("%s %w", word, err)
	}
	if now.Node != "" {
		return now, nil
	}
	of := &project{Key: "the newest release", Files: []projectFile{{Name: spec.UnifiedFileName}}, Head: projectHead{
		Plugin: map[string]spec.RepositoryRef{string(pluginWord(now.Of)): spec.RepositoryRef("@" + now.Of + ":latest")},
	}}
	r, err := registerProjects(of, builtinPlugins, src)
	if err != nil {
		return servingPlugin{}, err
	}
	return r.serving(word)
}

// absorbed are the nodes that the new body of n takes over. Only a node that names n can be one, and nothing may be lost
// with it: no node that stands in it, and none that names it.
func (p *writtenProject) absorbed(n *writtenNode, referrers []spec.KindNode, names []spec.Ref) (gone []*writtenNode, err error) {
	goes := func(ref spec.Ref) bool { return slices.Contains(names, ref) }
	for _, name := range names {
		if !slices.ContainsFunc(referrers, func(r spec.KindNode) bool { return r.Identity == name }) {
			return nil, callerror.Errorf("invalid", "its kind takes over %q, which does not reference it", name)
		}
		g := p.Nodes[p.at(name)]
		if len(g.placed()) > 0 {
			return nil, callerror.Errorf("invalid", "its kind takes over %q, in which other nodes stand", name)
		}
		gone = append(gone, g)
	}
	for _, other := range p.Nodes {
		for _, to := range other.Refs {
			if other != n && !goes(other.Identity) && goes(to) {
				return nil, callerror.Errorf("invalid", "its kind takes over %q, which %q names too", to, other.Identity)
			}
		}
	}
	return gone, nil
}

// placed are the nodes that certainly stand in n or beside it, for each has a kind word. A mapping without one can be a
// candy, and as well a field that the kind of n has no more: its migration has to see that.
func (n *writtenNode) placed() []*documentNode {
	return slices.DeleteFunc(slices.Concat(n.Inner, n.Beside), func(in *documentNode) bool { return in.Kind == defaultKind })
}

// places says whether a key in the body of n is the name of such a node.
func (n *writtenNode) places(key *yaml.Node) bool {
	return slices.ContainsFunc(n.placed(), func(in *documentNode) bool { return in.Key == key })
}

// body is what the documents say of n, without the nodes that certainly stand in it.
func (n *writtenNode) body() (spec.Opaque, error) {
	own := *n.Whole
	own.Content = nil
	for key, value := range entries(n.Whole) {
		if !n.places(key) {
			own.Content = append(own.Content, key, value)
		}
	}
	if line := mergesAt(&own); line > 0 {
		return nil, callerror.Errorf("invalid", "%s:%d: `<<` takes in what stands elsewhere, and a migration cannot say where to write: write the fields out", n.documentNode.File, line)
	}
	value, err := plain(&own)
	if err != nil {
		return nil, err
	}
	return value.(map[string]any), nil
}

// mergesAt is the line of a merge key in a value, or zero.
func mergesAt(n *yaml.Node) int {
	for _, child := range n.Content {
		if child.Tag == mergeTag {
			return child.Line
		}
		if line := mergesAt(child); line > 0 {
			return line
		}
	}
	return 0
}

// write puts a new body in the place of the one of n in the document top, and in what the document is to say. The nodes
// that stand in n stay as they are.
func (n *writtenNode) write(top *yaml.Node, meant map[string]any, body spec.Opaque) error {
	m, i, path := keyAt(top, n.Key)
	at := &m.Content[i+1]
	if n.Kind != defaultKind {
		path = append(path, n.Kind)
		for j := 0; j < len((*at).Content); j += 2 {
			if (*at).Content[j].Value == n.Kind {
				at = &(*at).Content[j+1]
				break
			}
		}
	}
	if (*at).Kind != yaml.MappingNode {
		return callerror.Errorf("invalid", "line %d: the body of %q stands elsewhere, under an anchor: write it here", n.Line, n.Identity)
	}
	all := map[string]any(maps.Clone(body))
	for key, value := range entries(n.Whole) {
		if !n.places(key) {
			continue
		}
		if _, both := all[key.Value]; both {
			return callerror.Errorf("invalid", "its new body has %q, which is the name of a node in it", key.Value)
		}
		var err error
		if all[key.Value], err = plain(value); err != nil {
			return err
		}
	}
	node, err := yamledit.Reshape(*at, all)
	if err != nil {
		return err
	}
	*at = node
	put(meant, path, all)
	return nil
}

// says holds a document to what it is to say. An edit under an anchor changes each node that has an alias of it.
func says(file string, data []byte, meant any) error {
	tree, err := readYAML(file, data)
	if err != nil {
		return err
	}
	said, err := plain(tree.Content[0])
	if err != nil {
		return err
	}
	got, _ := json.Marshal(said)
	want, _ := json.Marshal(meant)
	if !bytes.Equal(got, want) {
		return callerror.Errorf("invalid", "%s: an alias elsewhere takes in what this would change: write it out", file)
	}
	return nil
}

// keyAt is the mapping, with the index in it, in which a key stands as it does where key was read, and the keys on the way.
func keyAt(n, key *yaml.Node) (m *yaml.Node, at int, path []string) {
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		if n.Content[i].Line == key.Line && n.Content[i].Column == key.Column {
			return n, i, []string{key.Value}
		}
		if m, at, path = keyAt(n.Content[i+1], key); m != nil {
			return m, at, append([]string{resolved(n.Content[i]).Value}, path...)
		}
	}
	return nil, 0, nil
}

// remove takes what stands at a path out of a value.
func remove(in map[string]any, path []string) {
	for _, step := range path[:len(path)-1] {
		in, _ = in[step].(map[string]any)
	}
	delete(in, path[len(path)-1])
}

// put sets the value at path in body, and makes each map on the way that is not there.
func put(body map[string]any, path []string, value any) {
	for _, at := range path[:len(path)-1] {
		next, _ := body[at].(map[string]any)
		if next == nil {
			next = map[string]any{}
		}
		body[at], body = next, next
	}
	body[path[len(path)-1]] = value
}
