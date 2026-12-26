package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"regexp"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// projectDocuments is where the documents of a project write their nodes and repository references, and every
// repository that a document which is not refused names (D-PROTO-17, D-PROTO-18).
type projectDocuments struct {
	Report []spec.DocumentReport
	Repos  map[spec.Repo]bool
}

// projectDocumentsIn reads the project in dir as it stands, whether or not it loads. An error says that core cannot tell
// which documents the project has, or that an override is wrong: that is a fault of the invocation, and of no document.
// It is an error too when ctx ends, since the choices of revs can be many.
func projectDocumentsIn(ctx context.Context, dir string, builtin []builtinPlugin, src repoSource, fetch projectFetch) (projectDocuments, error) {
	var wrong []error
	if override := src.Override; override != nil {
		src.Override = func(repo string) (string, bool, error) {
			root, overridden, err := override(repo)
			if err != nil {
				wrong = appendNew(wrong, err)
			}
			return root, overridden, err
		}
	}
	r, _, err := openWhatReads(dir, builtin, src, fetch)
	if err != nil {
		return projectDocuments{}, err
	}
	scope := r.Scopes[0]
	if err := errors.Join(scope.Project.Hidden...); err != nil {
		return projectDocuments{}, err
	}
	answers := make([]*documentAnswer, len(scope.Project.Files))
	read := map[string][]documentAnswer{} // documents share the choices that they cannot tell apart
	for i, f := range scope.Project.Files {
		for choice, words := range scope.Words.choices(f) {
			if err := ctx.Err(); err != nil {
				return projectDocuments{}, err
			}
			if read[choice] == nil {
				if read[choice], err = r.answersWith(scope, words, src); err != nil {
					return projectDocuments{}, err
				}
			}
			with := read[choice][i]
			if answers[i] != nil {
				with = answers[i].or(with)
			}
			answers[i] = &with
		}
	}
	if err := errors.Join(wrong...); err != nil {
		return projectDocuments{}, err
	}
	out := projectDocuments{Repos: map[spec.Repo]bool{}}
	for _, a := range answers {
		out.Report = append(out.Report, a.Report)
		for _, repo := range a.Repos {
			out.Repos[repo] = true
		}
	}
	return out, nil
}

// documentAnswer is what one document writes, as the schema of one choice of revs has it.
type documentAnswer struct {
	Report spec.DocumentReport
	Repos  []spec.Repo // the ones it names, when it is not refused
	Open   bool        // it writes a word whose schema core cannot have
	Right  bool        // its nodes are those of a choice at which it is right
}

// or is the answer of two choices of revs. The order of the two says nothing about the nodes, the references and whether
// the document is refused; of two reasons to refuse it, one is given. A document that is right at one of them is
// answered, with the references of every one at which it is. One with a word whose schema core cannot have at either is
// refused, because it may write more references than the other shows.
func (a documentAnswer) or(b documentAnswer) documentAnswer {
	if b.before(a) {
		a, b = b, a
	}
	switch {
	case a.Open:
	case b.Open:
		b.Report.Node, b.Right = a.Report.Node, a.Right
		return b
	case b.Report.Error == nil: // and of a too, which is before it
		a.Report.Reference = new(inOrder(slices.Concat(*a.Report.Reference, *b.Report.Reference)))
		a.Repos = slices.Concat(a.Repos, b.Repos)
	}
	return a
}

// before says whether the nodes of a are taken before those of b: those of a right document, then those that take more
// names for kinds.
func (a documentAnswer) before(b documentAnswer) bool {
	if a.Right != b.Right {
		return a.Right
	}
	return cmp.Or(cmp.Compare(kindsIn(b.Report.Node), kindsIn(a.Report.Node)),
		cmp.Compare(fmt.Sprint(a.Report.Node), fmt.Sprint(b.Report.Node))) < 0
}

// kindsIn is how many of the nodes have a kind word.
func kindsIn(nodes []spec.NodePlace) int {
	n := 0
	for _, node := range nodes {
		if node.Kind != "" {
			n++
		}
	}
	return n
}

// choices is the scope once for each choice of revs that the project could make for a document, by a name of the choice:
// its plugin closure can reach a plugin at several revs of which it chooses none (D-PLUG-8). Where there is no such
// plugin, that is the scope itself. A plugin that the document names no word of has one rev here, because its schema
// judges nothing the document writes.
func (s wordScope) choices(document projectFile) iter.Seq2[string, wordScope] {
	written := map[string]bool{}
	var root yaml.Node
	if yaml.Unmarshal(document.Data, &root) == nil { // one that is no YAML is refused at any rev
		writtenIn(&root, written)
	}
	named := func(key spec.Key) bool {
		_, word, _ := strings.Cut(string(key), ":")
		return key == defaultKey || written[word]
	}
	revs := map[string][]servingPlugin{}
	for _, p := range s.Reached {
		if !slices.ContainsFunc(s.Declared, func(d servingPlugin) bool { return d.Repo == p.Repo }) {
			revs[p.Repo] = append(revs[p.Repo], p)
		}
	}
	var open [][]servingPlugin // the revs of each plugin that has several
	var count []int            // how many of them the document can tell apart
	for _, repo := range slices.Sorted(maps.Keys(revs)) {
		if of := revs[repo]; len(of) > 1 {
			open = append(open, of)
			if slices.ContainsFunc(of, func(p servingPlugin) bool { return slices.ContainsFunc(p.Words, named) }) {
				count = append(count, len(of))
			} else {
				count = append(count, 1)
			}
		}
	}
	return func(yield func(string, wordScope) bool) {
		at := make([]int, len(open))
		for {
			chosen := s
			chosen.Declared = slices.Clone(s.Declared)
			for i, of := range open {
				chosen.Declared = append(chosen.Declared, of[at[i]])
			}
			if !yield(fmt.Sprint(at), chosen) {
				return
			}
			next := 0
			for ; next < len(at); next++ {
				if at[next]++; at[next] < count[next] {
					break
				}
				at[next] = 0
			}
			if next == len(at) {
				return
			}
		}
	}
}

// writtenIn puts every key and every plain value of a document in written: a word of a plugin is one of them.
func writtenIn(n *yaml.Node, written map[string]bool) {
	if n.Kind == yaml.ScalarNode {
		written[n.Value] = true
	}
	for _, within := range n.Content { // an alias has none: what it stands for is written where its anchor is
		writtenIn(within, written)
	}
}

// defaultKey is the kind of a node that writes no kind word.
var defaultKey = wordKey(spec.WordUse{Class: "kind", Word: defaultKind})

// answersWith is what each document writes, as the schema of one choice of revs has it.
func (r *projectRegistry) answersWith(scope *projectScope, words wordScope, src repoSource) ([]documentAnswer, error) {
	schema, broken, err := r.schemaOfWhatComposes(words.schemaPlugins(r.builtins()))
	if err == nil {
		_ = scope.Project.parse(schema) // each document has its own part of the error
	}
	out := make([]documentAnswer, len(scope.Project.Files))
	for i, f := range scope.Project.Files {
		a := documentAnswer{Report: spec.DocumentReport{File: spec.RelPath(f.Name), Node: []spec.NodePlace{}}}
		if err != nil {
			a.Report.Error, a.Open = &spec.Error{Code: "unmet", Message: spec.Text(err.Error())}, true
			out[i] = a
			continue
		}
		doc := scope.Project.Docs[i]
		a.Report.Node = schema.Kinds.nodePlaces(doc)
		if a.Report.Error, a.Open = r.refusal(scope, words, doc, scope.Project.Words[i], broken); a.Report.Error == nil {
			a.Right = true
			places, repos, err := schema.Kinds.repositories(doc, src)
			if err != nil {
				return nil, err
			}
			a.Report.Reference, a.Repos = &places, repos
		}
		out[i] = a
	}
	return out, nil
}

// inOrder sorts the places of references, each one once: an alias stands for a value that is written once.
func inOrder(places []spec.ReferencePlace) []spec.ReferencePlace {
	slices.SortFunc(places, func(a, b spec.ReferencePlace) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
	return slices.Compact(places)
}

// schemaOfWhatComposes is the document schema of plugins without those whose own schema does not compose, which it
// answers with the reason by the plugin's key. Without the kind candy there is none.
func (r *projectRegistry) schemaOfWhatComposes(plugins []wordPlugin) (schema *documentSchema, broken map[string]error, err error) {
	r.schemas = map[string]*documentSchema{}
	if schema, err = r.composedSchema(plugins); err == nil {
		return schema, nil, nil
	}
	candy := func(p wordPlugin) bool { return slices.Contains(p.Keys, "kind:"+defaultKind) }
	whole := slices.DeleteFunc(slices.Clone(plugins), func(p wordPlugin) bool { return !candy(p) })
	others := slices.DeleteFunc(slices.Clone(plugins), candy)
	broken = map[string]error{}
	// To compose a schema takes a while, and few plugins are broken: a group that composes is taken as one.
	var add func(group []wordPlugin)
	add = func(group []wordPlugin) {
		with, err := r.composedSchema(slices.Concat(whole, group))
		switch {
		case err == nil:
			schema, whole = with, append(whole, group...)
		case len(group) < 2:
			for _, p := range group {
				broken[p.Label] = err
			}
		default:
			add(group[:len(group)/2])
			add(group[len(group)/2:])
		}
	}
	add(others)
	if schema == nil { // the candy is broken, or everything else is
		schema, err = r.composedSchema(whole)
		return schema, broken, err
	}
	return schema, broken, nil
}

// refusal is why a document is refused: it cannot be parsed, or it writes a word whose schema core cannot have (open). Parse
// takes a kind word it does not know for the name of a node, so the names that stand where one would are looked at too.
func (r *projectRegistry) refusal(s *projectScope, chosen wordScope, doc *parsedDocument, words documentWords, broken map[string]error) (refused *spec.Error, open bool) {
	var missing []error
	add := func(err error) { missing = appendNew(missing, err) }
	for _, w := range words.Words {
		for _, err := range r.leavesOpen(s, chosen, wordKey(w), broken, s.Project.Unread) {
			add(err)
		}
	}
	for _, name := range doc.namesInPlaceOfKinds() {
		// An import that cannot be read may bring the plugin whose word it is (D-PLUG-8).
		for _, err := range r.leavesOpen(s, chosen, spec.Key("kind:"+name), broken, s.Project.Unread) {
			add(err)
		}
	}
	open = missing != nil
	if doc.Err == nil && !open {
		return nil, false
	}
	code := "unmet"
	if doc.Err != nil {
		// A word whose plugin is not here is no word to Parse, which then says something else about it.
		code = "invalid"
		for _, lost := range r.Lost {
			add(lost.Err)
		}
		for _, err := range s.Project.Unread {
			add(err)
		}
		for _, key := range slices.Sorted(maps.Keys(broken)) {
			add(fmt.Errorf("plugin %s: %w", key, broken[key]))
		}
	}
	said := errors.Join(missing...)
	if doc.Err != nil {
		if said = doc.Err; missing != nil {
			said = fmt.Errorf("%w\nA word it writes may be one of these, which cannot be read:\n%w", doc.Err, errors.Join(missing...))
		}
	}
	return &spec.Error{Code: code, Message: spec.Text(said.Error())}, open
}

// namesInPlaceOfKinds are the names of the nodes that stand where a kind word would: in a node that writes none. No kind
// admits a node without a kind word beside it, so Parse refuses such a name there. A name with a dot is a kind word
// (D-PLUG-7), and one with a hyphen is none (D-NAME-2). Any other may be one only where no field stands beside it.
func (d *parsedDocument) namesInPlaceOfKinds() []string {
	var names []string
	for _, top := range d.Nodes {
		for n := range top.all() {
			if n.Kind != defaultKind {
				continue
			}
			for _, at := range n.Inner {
				if at.Name != defaultKind && (strings.Contains(at.Name, ".") || len(n.Body.Content) == 0 && !strings.Contains(at.Name, "-")) {
					names = append(names, at.Name)
				}
			}
		}
	}
	return names
}

// leavesOpen is what keeps core from the schema of a word in a scope: the plugin that serves it cannot be had, or one of
// unread may bring in the plugin that does. The schema of the word is that of the rev in chosen (D-PLUG-8).
func (r *projectRegistry) leavesOpen(s *projectScope, chosen wordScope, word spec.Key, broken map[string]error, unread []error) []error {
	served := func(p servingPlugin) bool { return p.serves(word) }
	if serving, err := resolveWord(chosen, r.builtins(), word); err == nil && broken[serving.Key] != nil {
		return []error{fmt.Errorf("plugin %s: %w", serving.Key, broken[serving.Key])}
	}
	if slices.ContainsFunc(s.Words.Own, served) {
		return nil
	}
	if repo, _ := spec.NormalizeRepoSpec(s.Project.Head.Repo); (&lostPlugin{Repo: repo, Word: pluginWord(repo)}).owns(word) {
		// The project's own plugin serves the word, and may stand in a document that cannot be read.
		for _, doc := range s.Project.Docs {
			if doc.Source == nil && doc.Err != nil {
				return []error{doc.Err}
			}
		}
	}
	serving, err := resolveWord(s.Words, r.builtins(), word)
	var declared, reached []error
	for _, lost := range r.Lost {
		switch {
		case !lost.owns(word):
		case lost.Origin.Project == s.Project && lost.Origin.Scope != scopePlugin:
			declared = append(declared, lost.Err)
		default:
			reached = append(reached, lost.Err)
		}
	}
	if declared != nil || err == nil && slices.ContainsFunc(s.Words.Declared, func(p servingPlugin) bool { return p.Repo == serving.Repo }) {
		return declared
	}
	if word == defaultKey {
		return reached // no document writes it
	}
	return append(reached, unread...)
}

// owns says whether a plugin that cannot be read owns a word: its words are named after its repository (D-PLUG-1,
// D-PLUG-7), or after the key of an entry that names none.
func (l lostPlugin) owns(word spec.Key) bool {
	_, bare, _ := strings.Cut(string(word), ":")
	name, _, apart := strings.Cut(bare, ".")
	return strings.ReplaceAll(name, "_", "-") == string(l.Word) && (apart || l.Repo == "" || strings.HasPrefix(l.Repo, firstPartyOwner+"/"))
}

// nodePlaces is every node a document writes, where its key starts. A key that no node can have as its name gives
// none, nor does anything below it.
func (t kindTable) nodePlaces(doc *parsedDocument) []spec.NodePlace {
	places := []spec.NodePlace{}
	var place func(n *documentNode, within string)
	place = func(n *documentNode, within string) {
		if n == nil || t.name.Unify(t.ctx.Encode(n.Name)).Validate() != nil {
			return
		}
		at := doc.placeOf(n.Key)
		node := spec.NodePlace{Name: spec.Ref(within + n.Name), Line: at.Line, Column: at.Column}
		if n.Kind != defaultKind {
			node.Kind = spec.Word(n.Kind)
		}
		places = append(places, node)
		for _, placed := range slices.Concat(n.Inner, n.Beside) {
			place(placed, within+n.Name+".")
		}
	}
	for _, n := range doc.Nodes {
		place(n, "")
	}
	slices.SortStableFunc(places, func(a, b spec.NodePlace) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
	return places
}

// repositories is every repository reference a document writes, where its value starts, and every repository it
// names, in a reference or in a field.
func (t kindTable) repositories(doc *parsedDocument, src repoSource) ([]spec.ReferencePlace, []spec.Repo, error) {
	places := []spec.ReferencePlace{}
	var repos []spec.Repo
	var errs []error
	walk := schemaWalk{table: t, scalar: func(value *yaml.Node, fields []cue.Value) {
		// A field takes one or the other, and a value that has not its form names no repository (D-REF-3).
		writes := func(definition string, form cue.Value) bool {
			return slices.ContainsFunc(fields, func(f cue.Value) bool { return admits(f, definition) }) &&
				form.Unify(t.ctx.Encode(value.Value)).Validate() == nil
		}
		if writes("#Repo", t.repo) {
			repos = append(repos, spec.Repo(value.Value))
		}
		if !writes("#RepositoryRef", t.repository) {
			return
		}
		repo, at, err := parseReference(spec.RepositoryRef(value.Value))
		if err != nil {
			errs = append(errs, err)
			return
		}
		place := doc.placeOf(value)
		place.Repo = reportedRepo(repo)
		if atRev.MatchString("@" + at) {
			place.Rev = spec.Rev(at)
		} else {
			place.Tag = spec.RepositoryTag(at)
		}
		if src.Override != nil {
			dir, overridden, err := src.Override(repo)
			if errs = append(errs, err); overridden {
				place.Override = spec.Directory(dir)
			}
		}
		repos, places = append(repos, place.Repo), append(places, place)
	}}
	for name, value := range doc.Directives {
		walk.field = name
		walk.written(value, fieldsOf([]cue.Value{t.document}, name))
	}
	for _, top := range doc.Nodes {
		for n := range top.all() {
			walk.mapping(n.Body, n.forms)
		}
	}
	return inOrder(places), repos, errors.Join(errs...)
}

// lineEnd is what the parser counts as the end of a line.
var lineEnd = regexp.MustCompile("\r\n|[\n\r\u0085\u2028\u2029]")

// placeOf is where a key or a value starts in a document. The parser places one that has an anchor or a tag at that,
// which stands before it.
func (d *parsedDocument) placeOf(n *yaml.Node) spec.ReferencePlace {
	at := spec.ReferencePlace{Line: spec.Line(n.Line), Column: spec.Line(n.Column)}
	if n.Anchor == "" && n.Style&yaml.TaggedStyle == 0 && n.Tag != "!" { // the parser gives the tag `!` no style
		return at
	}
	lines := lineEnd.Split(strings.TrimPrefix(string(d.Source), "\uFEFF"), -1) // it counts no byte order mark
	property := false
	for l := n.Line - 1; l < len(lines); l++ {
		text := []rune(lines[l])
		c := 0
		if l == n.Line-1 {
			c = n.Column - 1
		}
		for ; c < len(text); c++ {
			space := text[c] == ' ' || text[c] == '\t'
			switch {
			case space:
				property = false
			case property:
			case text[c] == '#':
				c = len(text)
			case text[c] == '&' || text[c] == '!':
				property = true
			default:
				return spec.ReferencePlace{Line: spec.Line(l + 1), Column: spec.Line(c + 1)}
			}
		}
		property = false
	}
	return at
}
