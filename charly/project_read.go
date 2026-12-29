package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// projectHead is what the Read stage takes from a root document. It is read before any schema exists,
// because the plugins it names bring the schema that judges the document. Root says that it has `repo:`, right or
// wrong, which makes its directory the root of a project (D-LOAD-7). Open is why the `plugin:` or the `import:` of
// the document is not wholly known, and Hidden why its `discover:` is not.
type projectHead struct {
	Root       bool
	Repo       string
	Plugin     map[string]spec.RepositoryRef
	PluginLine map[string]int
	Import     map[string]importEntry
	Discover   []string
	Open       []error
	Hidden     []error
}

// importEntry is what a namespace binds: a repository reference or a directory (D-LOAD-6, D-REF-3).
type importEntry struct {
	Ref  spec.RepositoryRef
	Path string
	Line int
}

func importEntryOf(n *yaml.Node) (importEntry, error) {
	e := importEntry{Line: n.Line}
	if n.Decode(&e.Ref) == nil {
		return e, nil
	}
	var at map[string]string
	if n.Decode(&at) != nil || len(at) != 1 || at["path"] == "" {
		return e, otherForm("import", fmt.Errorf("line %d: import: an entry is a repository reference or {path: <directory>}", n.Line))
	}
	e.Path = at["path"]
	return e, nil
}

// projectFile is one document of a project: its path below the project's directory, and its bytes.
type projectFile struct {
	Name string
	Data []byte
}

// project is one project of a load: the root, or an import at one rev. Files holds the root document
// first, and Words what its documents write, once they are parsed.
type project struct {
	Key     string // `repo@rev`, or the directory it is read from
	Dir     string
	Tag     spec.RepositoryTag // that it was first reached by
	Head    projectHead
	Files   []projectFile
	Imports map[string]*project // by namespace
	Unread  []error             // why a plugin that it or an import of it declares may be unknown
	Hidden  []error             // why it may have documents that are not among Files, none of which could declare a plugin
	Docs    []*parsedDocument
	Words   []documentWords
	kinds   kindTable // of its own document schema
}

// projectFetch answers the tree of a repository at a tag or a rev, and the key it is one project under.
type projectFetch func(repo, at string) (dir, key string, err error)

// fetchProject reads a repository from its fetch in the store, or from the working tree an authorized
// override names, which every reference to the repository shares (D-REF-9). A fetch ends with ctx.
func fetchProject(ctx context.Context) projectFetch {
	return func(repo, at string) (dir, key string, err error) {
		if dir, overridden, err := repoOverrideRootFor(repo); err != nil || overridden {
			return dir, pluginKey(repo, overrideKey), err
		}
		dir, rev, err := repositoryFiles(ctx, repo, at)
		return dir, pluginKey(repo, string(rev)), err
	}
}

// projectReader reads the projects of one load. A project is read once, whatever names it.
type projectReader struct {
	src   repoSource
	fetch projectFetch
	known map[string]*project
}

// readProjects reads the project in dir and every project its imports reach (the stage Read). After an error it
// goes on, and answers what it could read beside it.
func readProjects(dir string, src repoSource, fetch projectFetch) (*project, error) {
	reader := &projectReader{src: src, fetch: fetch, known: map[string]*project{}}
	root, err := realDir(dir)
	if err != nil {
		return nil, err
	}
	return reader.read(root, root, false)
}

func (r *projectReader) read(dir, key string, fetched bool) (*project, error) {
	if p, ok := r.known[key]; ok {
		return p, nil
	}
	p := &project{Key: key, Dir: dir, Imports: map[string]*project{}}
	r.known[key] = p
	var errs []error
	if err := p.readFiles(os.DirFS(dir)); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", key, err))
		if len(p.Files) == 0 { // its root document cannot be read, and no other one declares a plugin or an import
			p.Unread = append(p.Unread, err)
		}
	}
	p.Unread = append(p.Unread, p.Head.Open...)
	errs = append(errs, r.imports(p, fetched))
	return p, errors.Join(errs...)
}

// readProjectDocument reads the project that data, as the one document in file, writes, and every project its
// imports reach.
func readProjectDocument(file string, data []byte, src repoSource, fetch projectFetch) (*project, error) {
	p := &project{Key: file, Dir: filepath.Dir(file), Imports: map[string]*project{}}
	var err error
	if p.Head, err = readHead(data); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	p.Files = []projectFile{{Name: filepath.Base(file), Data: data}}
	reader := &projectReader{src: src, fetch: fetch, known: map[string]*project{file: p}}
	return p, reader.imports(p, false)
}

// imports reads every project the head of p imports.
func (r *projectReader) imports(p *project, fetched bool) error {
	var errs []error
	r.src.prepare(func(yield func(spec.RepositoryRef) bool) {
		for _, e := range p.Head.Import { // a directory has no reference
			if !yield(e.Ref) {
				return
			}
		}
	})
	for _, namespace := range slices.Sorted(maps.Keys(p.Head.Import)) {
		entry := p.Head.Import[namespace]
		imported, err := r.importOf(p, entry, fetched)
		of := func(err error) error {
			return fmt.Errorf("%s:%d: import %q: %w", filepath.Join(p.Dir, spec.UnifiedFileName), entry.Line, namespace, err)
		}
		if err != nil {
			errs = append(errs, of(err))
		}
		if imported == nil {
			p.Unread = append(p.Unread, of(err))
			continue
		}
		p.Imports[namespace] = imported
		for _, err := range imported.Unread {
			p.Unread = append(p.Unread, of(err))
		}
	}
	return errors.Join(errs...)
}

// importOf reads the project an entry binds. A project reached at a tag or a rev has no directory import:
// the directory is no part of what the repository published (D-REF-6).
func (r *projectReader) importOf(p *project, e importEntry, fetched bool) (*project, error) {
	if e.Path == "" {
		repo, at, err := parseReference(e.Ref)
		if err != nil {
			return nil, otherForm("import", err)
		}
		dir, key, err := r.fetch(repo, at)
		if err != nil {
			return nil, err
		}
		read, err := r.imported(dir, key, true, string(e.Ref))
		if read.Tag == "" && atRev.MatchString(key) && !strings.HasSuffix(key, "@"+at) {
			read.Tag = spec.RepositoryTag(at)
		}
		return read, err
	}
	if fetched {
		return nil, fmt.Errorf("{path: %s} names a directory, and a project reached at a tag or a rev imports repositories only", e.Path)
	}
	at := e.Path
	if !filepath.IsAbs(at) {
		at = filepath.Join(p.Dir, at)
	}
	dir, err := realDir(at)
	if err != nil {
		return nil, err
	}
	return r.imported(dir, dir, false, e.Path)
}

// imported reads a project that an entry names as written. A directory whose root document has no `repo:` is no project;
// of a document that cannot be read nobody knows.
func (r *projectReader) imported(dir, key string, fetched bool, written string) (*project, error) {
	p, err := r.read(dir, key, fetched)
	if len(p.Unread) == 0 && !p.Head.Root {
		err = errors.Join(err, fmt.Errorf("the %s of %s has no `repo:`, so it is no project", spec.UnifiedFileName, written))
	}
	return p, err
}

// realDir is the one name of a directory, so that two paths to it are one project.
func realDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// readFiles reads the root document of the project in tree and every document its `discover:` finds.
func (p *project) readFiles(tree fs.FS) error {
	root, err := fs.ReadFile(tree, spec.UnifiedFileName)
	if err != nil {
		return err
	}
	var errs []error
	if p.Head, err = readHead(root); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", spec.UnifiedFileName, err))
	}
	p.Hidden = p.Head.Hidden
	var names []string
	for _, dir := range p.Head.Discover {
		found, err := discoveredDocuments(tree, []string{dir})
		errs, names = append(errs, err), append(names, found...)
		if errors.As(err, new(*fs.PathError)) { // one that cannot be read; any other entry with an error reaches nothing
			p.Hidden = append(p.Hidden, err)
		}
	}
	slices.Sort(names)
	p.Files = []projectFile{{Name: spec.UnifiedFileName, Data: root}}
	for _, name := range slices.Compact(names) {
		if name == spec.UnifiedFileName {
			continue
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			errs, p.Hidden = append(errs, err), append(p.Hidden, err)
			continue
		}
		p.Files = append(p.Files, projectFile{Name: name, Data: data})
	}
	return errors.Join(errs...)
}

// readHead decodes the directives of a root document that name other documents. The composed schema
// judges the whole document later.
func readHead(root []byte) (projectHead, error) {
	var head projectHead
	doc, twice, err := topLevel(root)
	if doc == nil {
		head.Open, head.Hidden = []error{err}, []error{err}
		return head, err
	}
	if _, err := onlyDocument(root); err != nil { // the parse of the document reports it, and the second may write any of them
		head.Open, head.Hidden = []error{err}, []error{err}
	}
	_, head.Root = doc["repo"]
	errs := []error{err}
	take := func(key string, into any) error {
		value, ok := doc[key]
		if !ok {
			return nil
		}
		var err error
		if value.Decode(into) != nil {
			err = otherForm(key, fmt.Errorf("line %d: %s: it is not of its form", value.Line, key))
			errs = append(errs, err)
		}
		return cmp.Or(err, twice[key])
	}
	_ = take("repo", &head.Repo) // errs has each error
	var plugins, imports map[string]yaml.Node
	for _, err := range []error{take("plugin", &plugins), take("import", &imports)} {
		if err != nil {
			head.Open = append(head.Open, err)
		}
	}
	head.Import = map[string]importEntry{}
	for _, namespace := range slices.Sorted(maps.Keys(imports)) {
		written := imports[namespace]
		entry, err := importEntryOf(&written)
		if err != nil {
			errs, head.Open = append(errs, err), append(head.Open, err)
			continue
		}
		head.Import[namespace] = entry
	}
	var directories []yaml.Node
	if err := take("discover", &directories); err != nil {
		head.Hidden = append(head.Hidden, err)
	}
	for _, written := range directories {
		var directory string
		if written.Decode(&directory) != nil {
			err := otherForm("discover", fmt.Errorf("line %d: discover: an entry is a directory of the project", written.Line))
			errs, head.Hidden = append(errs, err), append(head.Hidden, err)
			continue
		}
		head.Discover = append(head.Discover, directory)
	}
	head.Plugin, head.PluginLine = map[string]spec.RepositoryRef{}, map[string]int{}
	for name, value := range plugins {
		head.PluginLine[name] = value.Line
		var ref spec.RepositoryRef
		if value.Decode(&ref) != nil {
			// The walk of the declarations refuses it with what is written, as it does any other value that is no reference.
			written, err := yaml.Marshal(&value)
			errs = append(errs, err)
			ref = spec.RepositoryRef(bytes.TrimSpace(written))
		}
		head.Plugin[name] = ref
	}
	return head, errors.Join(errs...)
}

// topLevel is what a document writes at its top, by key, also when it writes one twice: the first counts, and the
// second is an error beside it, which twice has by key. A document that is neither a mapping nor empty has nothing but
// the error.
func topLevel(data []byte) (doc map[string]yaml.Node, twice map[string]error, err error) {
	var tree yaml.Node
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil, nil, err
	}
	doc, twice = map[string]yaml.Node{}, map[string]error{}
	if len(tree.Content) == 0 {
		return doc, nil, nil
	}
	top := resolved(tree.Content[0])
	if top.Kind != yaml.MappingNode {
		if err := top.Decode(&doc); err != nil {
			return nil, nil, err
		}
		return map[string]yaml.Node{}, nil, nil // it is empty
	}
	lines := map[string]int{}
	var errs []error
	for key, value := range entries(top) {
		if line, ok := lines[key.Value]; ok {
			twice[key.Value] = fmt.Errorf("line %d: %q is already written at line %d", key.Line, key.Value, line)
			errs = append(errs, twice[key.Value])
			continue
		}
		doc[key.Value], lines[key.Value] = *value, key.Line
	}
	return doc, twice, errors.Join(errs...)
}
