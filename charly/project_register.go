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
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// projectRegistry is what the Register stage finds: every plugin of the load, and for each project the
// ones its words resolve among.
type projectRegistry struct {
	Scopes  []*projectScope // the root project first
	Decls   []declaration
	Reached []servingPlugin // what each declaration serves
	Builtin []builtinServing

	schemas map[string]*documentSchema // by the plugins and words they are composed of
	reader  *projectReader
	builtin []builtinPlugin
	source  repoSource
}

// parsed parses a registered project and every project it reaches. What a `require:` names is known only
// once a document is parsed, so a repository found there is one more project, and the load registers again
// with it.
func (r *projectRegistry) parsed() (*projectRegistry, error) {
	schemas := map[string]*documentSchema{}
	for {
		r.schemas = schemas
		parsed := r.parse()
		found, err := r.readRequired(r.reader)
		if err != nil {
			return nil, errors.Join(parsed, err)
		}
		if !found {
			return r, parsed
		}
		if r, err = registerProjects(r.Scopes[0].Project, r.reader, r.builtin, r.source); err != nil {
			return nil, err
		}
	}
}

// readRequired reads every repository a reference list names that is no project of the load yet, and says
// whether there was one.
func (r *projectRegistry) readRequired(reader *projectReader) (bool, error) {
	found := false
	var errs []error
	for _, s := range r.Scopes {
		p := s.Project
		for _, doc := range p.Docs {
			for _, top := range doc.Nodes {
				for n := range top.all() {
					w := schemaWalk{table: p.kinds, reference: func(ref *yaml.Node, _ []string) {
						if !namesRepository(ref.Value) || p.Required[ref.Value] != nil {
							return
						}
						required, err := reader.repository(spec.RepositoryRef(ref.Value))
						if err != nil {
							errs = append(errs, fmt.Errorf("%s:%d: %s: %w", n.File, ref.Line, n.Name, err))
							return
						}
						p.Required[ref.Value], found = required, true
					}}
					w.mapping(n.Body, p.kinds.Kinds[n.Kind].forms)
				}
			}
		}
	}
	return found, errors.Join(errs...)
}

// namesRepository says whether a reference is a repository's and no node's.
func namesRepository(ref string) bool { return strings.HasPrefix(ref, "@") }

// composedSchema is the document schema of a set of plugins, which every project that has the set shares.
func (r *projectRegistry) composedSchema(plugins []wordPlugin) (*documentSchema, error) {
	var set strings.Builder
	for _, p := range plugins {
		fmt.Fprintln(&set, p.Label, p.Keys)
	}
	if schema, ok := r.schemas[set.String()]; ok {
		return schema, nil
	}
	schema, err := composeDocumentSchema(plugins)
	if err == nil && r.schemas != nil {
		r.schemas[set.String()] = schema
	}
	return schema, err
}

// projectScope is one project of the load with the plugins its words resolve among. Its namespace is the
// shortest way to it from the root document, and the first by name of equally short ones (D-ROLE-8).
type projectScope struct {
	Namespace []spec.Name
	Project   *project
	Words     wordScope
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
		for _, ref := range slices.Sorted(maps.Keys(s.Project.Required)) {
			// No namespace binds it, so its nodes are named by the repository.
			repo, _, _ := parseReference(spec.RepositoryRef(ref))
			to(path.Base(repo), s.Project.Required[ref])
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
			for _, required := range p.Required {
				reach(required)
			}
		}
	}
	reach(p)
	return reached
}

// registerProjects reads every plugin the projects of a load can use, as data: those their `plugin:`
// declares, each one's own, and the built-in ones (D-PLUG-4, D-PLUG-8).
func registerProjects(root *project, reader *projectReader, builtin []builtinPlugin, src repoSource) (*projectRegistry, error) {
	r := &projectRegistry{Scopes: projectScopes(root), reader: reader, builtin: builtin, source: src}
	var err error
	if r.Decls, err = declarationWalk(r.Scopes, withBuiltins(src, builtin)); err != nil {
		return nil, err
	}
	if r.Builtin, err = serveBuiltins(builtin, src); err != nil {
		return nil, fmt.Errorf("closure: %w", err)
	}
	for _, d := range r.Decls {
		p := servingPlugin{Key: d.key(), Repo: d.Repo, Tree: d.tree}.stating(d.Repo, d.doc)
		if d.dir != "" {
			p.Dir = filepath.Join(d.dir, d.doc.Dir)
		}
		r.Reached = append(r.Reached, p)
	}
	for _, s := range r.Scopes {
		if s.Words.Own, err = ownPlugins(s.Project); err != nil {
			return nil, err
		}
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
	return r, nil
}

// ownPlugins returns the plugin candies of a project's own documents (D-PLUG-8).
func ownPlugins(p *project) ([]servingPlugin, error) {
	var own []servingPlugin
	repo := ""
	if p.Head.Repo != "" {
		repo, _ = spec.NormalizeRepoSpec(p.Head.Repo)
	}
	for _, f := range p.Files {
		var nodes map[string]yaml.Node
		if err := yaml.Unmarshal(f.Data, &nodes); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Join(p.Dir, f.Name), err)
		}
		for _, name := range slices.Sorted(maps.Keys(nodes)) {
			keys, module := provideOf(nodes[name]), manifestOf(nodes[name]).Module
			if len(keys) == 0 || module == "" {
				continue // it provides capabilities, if anything
			}
			if repo == "" {
				return nil, fmt.Errorf("%s: %s is a plugin, and the project states no `repo:`, which its words are named after (D-PLUG-1)", filepath.Join(p.Dir, f.Name), name)
			}
			tree, err := fs.Sub(os.DirFS(p.Dir), path.Dir(f.Name))
			if err != nil {
				return nil, err
			}
			doc := pluginRepoDoc{Module: module, Keys: keys, APIs: apisOf(nodes[name]), Secrets: secretsOf(nodes[name])}
			own = append(own, ownPlugin(filepath.Join(p.Dir, path.Dir(f.Name)), name, tree).stating(repo, doc))
		}
	}
	return own, nil
}

func (r *projectRegistry) builtins() []servingPlugin {
	out := make([]servingPlugin, len(r.Builtin))
	for i, b := range r.Builtin {
		out[i] = b.servingPlugin
	}
	return out
}

// parse composes the document schema of each project from the plugins its words resolve to, and parses
// the project's documents with it (D-SCH-8).
func (r *projectRegistry) parse() error {
	var errs []error
	for _, s := range r.Scopes {
		schema, err := r.composedSchema(s.Words.schemaPlugins(r.builtins()))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Project.Key, err))
			continue
		}
		errs = append(errs, s.Project.parse(schema))
	}
	return errors.Join(errs...)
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

// parse parses the documents of a project. A name defined twice names both documents.
func (p *project) parse(schema *documentSchema) error {
	var errs []error
	p.kinds, p.Docs, p.Words = schema.Kinds, nil, nil
	defined := map[string]*documentNode{}
	for i, f := range p.Files {
		doc, err := schema.Kinds.parseDocument(filepath.Join(p.Dir, f.Name), f.Data, i == 0)
		if err != nil {
			errs = append(errs, err)
		}
		if doc == nil {
			continue
		}
		p.Docs = append(p.Docs, doc)
		p.Words = append(p.Words, schema.Kinds.writtenWords(doc))
		for _, n := range doc.Nodes {
			if n == nil {
				continue
			}
			if first := defined[n.Name]; first != nil {
				errs = append(errs, fmt.Errorf("%s:%d: %q is defined at %s:%d too", n.File, n.Line, n.Name, first.File, first.Line))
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
