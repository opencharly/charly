package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
)

// projectRegistry is what the Register stage finds: every plugin of the load, and for each project the
// ones its words resolve among.
type projectRegistry struct {
	Scopes  []*projectScope // the root project first
	Decls   []declaration
	Lost    []lostPlugin
	Reached []servingPlugin // what each declaration serves
	Builtin []builtinServing
	host    func(local string) (*projectRegistry, error) // the local document alone, whose words the host writes (D-PLUG-5)
}

// projectScope is one project of the load with the plugins its words resolve among. Its namespace is the
// shortest way to it from the root document, and the first by name of equally short ones (D-ROLE-8).
type projectScope struct {
	Namespace []spec.Name
	Project   *project
	Words     wordScope
	guests    []wordPlugin      // those that define a word which a `default:` written elsewhere gives its nodes
	reaches   map[*project]bool // the project and every project it imports, directly or not
}

// projectScopes lists every project of the load once, the root first and a nearer one before one farther.
func projectScopes(root *project) []*projectScope {
	scopes := []*projectScope{{Project: root, reaches: reachedFrom(root)}}
	seen := map[*project]bool{root: true}
	for at := 0; at < len(scopes); at++ {
		s := scopes[at]
		var next []*projectScope
		to := func(name string, p *project) {
			next = append(next, &projectScope{Namespace: append(slices.Clone(s.Namespace), spec.Name(name)), Project: p})
		}
		for _, name := range slices.Sorted(maps.Keys(s.Project.Imports)) {
			to(name, s.Project.Imports[name])
		}
		slices.SortStableFunc(next, func(a, b *projectScope) int { return slices.Compare(a.Namespace, b.Namespace) })
		for _, n := range next {
			if !seen[n.Project] {
				seen[n.Project], n.reaches = true, reachedFrom(n.Project)
				scopes = append(scopes, n)
			}
		}
	}
	return scopes
}

// reachedFrom is the project and every project its imports reach.
func reachedFrom(p *project) map[*project]bool {
	reached := map[*project]bool{}
	var reach func(p *project)
	reach = func(p *project) {
		if !reached[p] {
			reached[p] = true
			for _, imported := range p.Imports {
				reach(imported)
			}
		}
	}
	reach(p)
	return reached
}

// registerProjects reads every plugin the projects of a load can use, as data: those their `plugin:`
// declares, each one's own, and the built-in ones (D-PLUG-4, D-PLUG-8). After an error it goes on, and answers what it
// found beside it.
func registerProjects(root *project, builtin []builtinPlugin, src repoSource) (*projectRegistry, error) {
	r := &projectRegistry{Scopes: projectScopes(root)}
	r.host = func(local string) (*projectRegistry, error) { return openProject("", local, builtin, src, nil) }
	var errs []error
	r.Decls, r.Lost = declarationWalk(r.Scopes, withBuiltins(src, builtin))
	var lost []lostPlugin
	r.Builtin, lost = serveBuiltins(builtin, src)
	r.Lost = append(r.Lost, lost...)
	add := func(err error) { errs = appendNew(errs, err) }
	for _, lost := range r.Lost {
		add(lost.Err)
	}
	for _, d := range r.Decls {
		p := servingPlugin{Key: d.key(), Repo: d.Repo, Tree: d.tree}.stating(d.Repo, d.doc)
		if d.dir != "" {
			p.Dir = filepath.Join(d.dir, d.doc.Dir)
		}
		if err := p.mayList(d.Repo); err != nil {
			add(fmt.Errorf("closure: %w", err))
		}
		r.Reached = append(r.Reached, p)
	}
	for _, s := range r.Scopes {
		var err error
		s.Words.Own, err = ownPlugins(s.Project)
		add(err)
		for i, d := range r.Decls {
			declares, reaches := false, false
			for _, o := range d.Paths {
				reaches = reaches || s.reaches[o.Origin.Project]
				declares = declares || o.Origin.Project == s.Project && o.Origin.Scope != scopePlugin
			}
			if declares {
				s.Words.Declared = append(s.Words.Declared, r.Reached[i])
			}
			if reaches {
				s.Words.Reached = append(s.Words.Reached, r.Reached[i])
			}
		}
	}
	return r, errors.Join(errs...)
}

// appendNew appends an error whose text is not among errs yet: one cause may stand in the way of several plugins.
func appendNew(errs []error, err error) []error {
	if err == nil || slices.ContainsFunc(errs, func(other error) bool { return other.Error() == err.Error() }) {
		return errs
	}
	return append(errs, err)
}

// ownPlugins returns the plugin candies of a project's own documents (D-PLUG-8).
func ownPlugins(p *project) ([]servingPlugin, error) {
	var own []servingPlugin
	var errs []error
	repo := ""
	if p.Head.Repo != "" {
		repo, _ = spec.NormalizeRepoSpec(p.Head.Repo)
	}
	for i, f := range p.Files {
		nodes, _, err := topLevel(f.Data)
		if err != nil && i > 0 { // readHead has said it of the root document
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Join(p.Dir, f.Name), err))
		}
		for _, name := range slices.Sorted(maps.Keys(nodes)) {
			keys, module := provideOf(nodes[name]), manifestOf(nodes[name]).Module
			if len(keys) == 0 || module == "" {
				continue // it provides capabilities, if anything
			}
			if repo == "" {
				errs = append(errs, fmt.Errorf("%s: %s is a plugin, and the project states no `repo:`, which its words are named after (D-PLUG-1)", filepath.Join(p.Dir, f.Name), name))
				continue
			}
			tree, err := fs.Sub(os.DirFS(p.Dir), path.Dir(f.Name))
			if err != nil {
				errs = append(errs, err)
				continue
			}
			packages, err := packagesOf(nodes[name])
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %s: %w", filepath.Join(p.Dir, f.Name), name, err))
				continue
			}
			doc := pluginRepoDoc{Module: module, Keys: keys, APIs: listedUnder(nodes[name], "api"), Rows: listedUnder(nodes[name], "host"), Secrets: secretsOf(nodes[name]), Packages: packages}
			plugin := ownPlugin(filepath.Join(p.Dir, path.Dir(f.Name)), name, tree).stating(repo, doc)
			if err := plugin.mayList(repo); err != nil {
				errs = append(errs, err)
			}
			own = append(own, plugin)
		}
	}
	return own, errors.Join(errs...)
}

func (r *projectRegistry) builtins() []servingPlugin {
	out := make([]servingPlugin, len(r.Builtin))
	for i, b := range r.Builtin {
		out[i] = b.servingPlugin
	}
	return out
}

// parse composes the document schema of each project from the plugins its words resolve to, and parses
// the project's documents with it (D-SCH-8). A `default:` reaches the nodes too that an instance takes from an imported
// project, so what it writes and that project does not serve joins that project's schema (D-REF-6).
func (r *projectRegistry) parse() error {
	builtins := r.builtins()
	parse := func(scopes []*projectScope) error {
		var errs []error
		for _, s := range scopes {
			schema, err := composeDocumentSchema(append(s.Words.schemaPlugins(builtins), s.guests...))
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", s.Project.Key, err))
				continue
			}
			errs = append(errs, s.Project.parse(schema))
		}
		return errors.Join(errs...)
	}
	if err := parse(r.Scopes); err != nil {
		return err
	}
	borrowed := map[*projectScope]bool{}
	for _, s := range r.Scopes {
		words, plugins := s.Project.defaultWords(), s.Words.schemaPlugins(builtins)
		for _, imported := range r.Scopes {
			if s.reaches[imported.Project] && imported.borrow(builtins, plugins, words) {
				borrowed[imported] = true
			}
		}
	}
	return parse(slices.DeleteFunc(slices.Clone(r.Scopes), func(s *projectScope) bool { return !borrowed[s] }))
}

// defaultWords are the words that a project writes in its `default:` and in those of its nodes.
func (p *project) defaultWords() map[spec.Key]bool {
	var written wordUses
	walk := schemaWalk{table: p.kinds, word: written.add}
	for _, doc := range p.Docs {
		if at := doc.Directives["default"]; at != nil {
			walk.value(at, shapesOf(fieldsOf([]cue.Value{p.kinds.document}, "default")))
		}
		for _, top := range doc.Nodes {
			for n := range top.all() {
				if at := field(n.Body, "default"); at != nil {
					walk.value(at, shapesOf(fieldsOf(n.forms, "default")))
				}
			}
		}
	}
	words := map[spec.Key]bool{}
	for _, w := range written {
		words[wordKey(w)] = true
	}
	return words
}

// borrow gives the schema of a scope those of words that nothing in it serves, each with the plugin among from that
// defines it, and says whether there was one.
func (s *projectScope) borrow(builtin []servingPlugin, from []wordPlugin, words map[spec.Key]bool) bool {
	more := false
	for _, p := range from {
		for _, word := range p.Keys {
			_, err := resolveWord(s.Words, builtin, word)
			if !words[word] || err == nil || slices.ContainsFunc(s.guests, func(g wordPlugin) bool { return slices.Contains(g.Keys, word) }) {
				continue
			}
			at := slices.IndexFunc(s.guests, func(g wordPlugin) bool { return g.Label == p.Label })
			if at < 0 {
				at, s.guests = len(s.guests), append(s.guests, wordPlugin{Label: p.Label, Tree: p.Tree})
			}
			s.guests[at].Keys, more = append(s.guests[at].Keys, word), true
		}
	}
	return more
}

// schemaPlugins are the plugins that define the words of a scope, each with the words that resolve to it.
// A word two revs serve, which the project does not choose between, is left out: it is an error only
// where a document writes it (D-VAL-25).
func (s wordScope) schemaPlugins(builtin []servingPlugin) []wordPlugin {
	byKey := map[string]*wordPlugin{}
	words := map[spec.Key]bool{}
	for _, p := range slices.Concat(s.Own, s.Declared, s.Reached, builtin) {
		for _, word := range p.Words {
			words[word] = true
		}
	}
	for _, word := range slices.Sorted(maps.Keys(words)) {
		p, err := resolveWord(s, builtin, word)
		if err != nil {
			continue
		}
		if byKey[p.Key] == nil {
			byKey[p.Key] = &wordPlugin{Label: p.Key, Tree: p.Tree}
		}
		byKey[p.Key].Keys = append(byKey[p.Key].Keys, word)
	}
	out := make([]wordPlugin, 0, len(byKey))
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		out = append(out, *byKey[key])
	}
	return out
}

// parse parses the documents of a project. A name defined twice refuses both documents.
func (p *project) parse(schema *documentSchema) error {
	var errs []error
	p.kinds, p.Docs, p.Words = schema.Kinds, nil, nil
	defined := map[string]*documentNode{}
	in := map[*documentNode]*parsedDocument{}
	for i, f := range p.Files {
		file := filepath.Join(p.Dir, f.Name)
		doc, err := schema.Kinds.parseDocument(file, f.Data, i == 0)
		if doc == nil {
			doc = &parsedDocument{File: file}
		}
		if doc.Err = err; err != nil {
			errs = append(errs, err)
		}
		p.Docs = append(p.Docs, doc)
		p.Words = append(p.Words, schema.Kinds.writtenWords(doc))
		for _, n := range doc.Nodes {
			if n == nil {
				continue
			}
			in[n] = doc
			if first := defined[n.Name]; first != nil {
				twice := fmt.Errorf("%s:%d: %q is defined at %s:%d too", n.File, n.Line, n.Name, first.File, first.Line)
				errs = append(errs, twice)
				if in[first] != doc {
					in[first].Err, doc.Err = errors.Join(in[first].Err, twice), errors.Join(doc.Err, twice)
				}
				continue
			}
			defined[n.Name] = n
		}
	}
	return errors.Join(errs...)
}

// closure reports the plugin closure of the root project (D-PLUG-6): every plugin a path of declarations
// brings in, and every built-in plugin a word resolves to outside it, which no path brought in. Each word
// resolves in the project that writes it (D-PLUG-8).
func (r *projectRegistry) closure() (spec.ClosureOutput, error) {
	out := spec.ClosureOutput{Plugin: []spec.ClosurePlugin{}}
	used, carried := map[string]bool{}, map[string]bool{}
	for _, b := range r.Builtin {
		carried[b.Key] = b.Override == ""
	}
	for _, s := range r.Scopes {
		s.Words.Docs = s.Project.Words
		rows, err := resolveWords(s.Words, r.builtins())
		if err != nil {
			return out, fmt.Errorf("closure: %w", err)
		}
		for _, row := range rows {
			used[row.Plugin.Key] = true
		}
	}
	report := func(p servingPlugin, entry spec.ClosurePlugin) {
		entry.Word, entry.Repo, entry.Provide = pluginWord(p.Repo), reportedRepo(p.Repo), p.Provide
		entry.Used = entry.Used || used[p.Key]
		entry.Run = "binary"
		if carried[p.Key] {
			entry.Run = "in_process"
		}
		out.Plugin = append(out.Plugin, entry)
	}
	listed := map[string]bool{}
	for i, d := range r.Decls {
		listed[r.Reached[i].Key] = true
		entry := spec.ClosurePlugin{Rev: d.Rev, Tag: d.Tags, Via: d.viaPaths(), Used: d.declaredByPlugin()}
		if d.Override {
			entry.Override = spec.Text(d.dir)
		}
		report(r.Reached[i], entry)
	}
	for _, b := range r.Builtin {
		if used[b.Key] && !listed[b.Key] {
			report(b.servingPlugin, spec.ClosurePlugin{Rev: b.Rev, Tag: b.Tags, Via: [][]spec.Name{}, Override: spec.Text(b.Override)})
		}
	}
	return out, nil
}
