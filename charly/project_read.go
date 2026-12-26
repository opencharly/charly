package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// projectHead is what the Read stage takes from a root document. It is read before any schema exists,
// because the plugins it names bring the schema that judges the document.
type projectHead struct {
	Repo     string
	Plugin   map[string]spec.RepositoryRef
	Import   map[string]importEntry
	Discover []string
}

// importEntry is what a namespace binds: a repository reference or a directory (D-LOAD-6, D-REF-3).
type importEntry struct {
	Ref  spec.RepositoryRef
	Path string
}

func (e *importEntry) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&e.Ref)
	}
	var at map[string]string
	if err := n.Decode(&at); err != nil || len(at) != 1 || at["path"] == "" {
		return fmt.Errorf("line %d: an import is a repository reference or {path: <directory>}", n.Line)
	}
	e.Path = at["path"]
	return nil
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
	Head    projectHead
	Files   []projectFile
	Imports map[string]*project // by namespace
	Docs    []*parsedDocument
	Words   []documentWords
	kinds   kindTable // of its own document schema
}

// projectFetch answers the tree of a repository at a tag or a rev, and the key it is one project under.
type projectFetch func(repo, at string) (dir, key string, err error)

// fetchProject reads a repository from its fetch in the store, or from the working tree an authorized
// override names, which every reference to the repository shares (D-REF-9).
func fetchProject(repo, at string) (dir, key string, err error) {
	if dir, overridden, err := repoOverrideRootFor(repo); err != nil || overridden {
		return dir, pluginKey(repo, overrideKey), err
	}
	dir, rev, err := repositoryFiles(repo, at)
	return dir, pluginKey(repo, string(rev)), err
}

// projectReader reads the projects of one load. A project is read once, whatever names it.
type projectReader struct {
	src   repoSource
	fetch projectFetch
	known map[string]*project
}

// readProjects reads the project in dir and every project its imports reach (the stage Read).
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
	if err := p.readFiles(os.DirFS(dir)); err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return p, r.imports(p, fetched)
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
	r.src.prepare(func(yield func(spec.RepositoryRef) bool) {
		for _, e := range p.Head.Import { // a directory has no reference
			if !yield(e.Ref) {
				return
			}
		}
	})
	var errs []error
	for _, namespace := range slices.Sorted(maps.Keys(p.Head.Import)) {
		imported, err := r.importOf(p, p.Head.Import[namespace], fetched)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: import %q: %w", filepath.Join(p.Dir, spec.UnifiedFileName), namespace, err))
			continue
		}
		p.Imports[namespace] = imported
	}
	return errors.Join(errs...)
}

// repository reads the project a repository reference names (D-REF-3).
func (r *projectReader) repository(ref spec.RepositoryRef) (*project, error) {
	repo, at, err := parseReference(ref)
	if err != nil {
		return nil, err
	}
	dir, key, err := r.fetch(repo, at)
	if err != nil {
		return nil, err
	}
	return r.read(dir, key, true)
}

// importOf reads the project an entry binds. A project reached at a tag or a rev has no directory import:
// the directory is no part of what the repository published (D-REF-6).
func (r *projectReader) importOf(p *project, e importEntry, fetched bool) (*project, error) {
	if e.Path == "" {
		return r.repository(e.Ref)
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
	return r.read(dir, dir, false)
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
	if p.Head, err = readHead(root); err != nil {
		return fmt.Errorf("%s: %w", spec.UnifiedFileName, err)
	}
	names, err := discoveredDocuments(tree, p.Head.Discover)
	if err != nil {
		return err
	}
	p.Files = []projectFile{{Name: spec.UnifiedFileName, Data: root}}
	for _, name := range names {
		if name == spec.UnifiedFileName {
			continue
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		p.Files = append(p.Files, projectFile{Name: name, Data: data})
	}
	return nil
}

// readHead decodes the directives of a root document that name other documents. The composed schema
// judges the whole document later.
func readHead(root []byte) (projectHead, error) {
	var head projectHead
	var doc map[string]yaml.Node
	if err := yaml.Unmarshal(root, &doc); err != nil {
		return head, err
	}
	var errs []error
	take := func(key string, into any) {
		if value, ok := doc[key]; ok {
			if err := value.Decode(into); err != nil {
				errs = append(errs, fmt.Errorf("line %d: %s: %w", value.Line, key, err))
			}
		}
	}
	take("repo", &head.Repo)
	take("plugin", &head.Plugin)
	take("import", &head.Import)
	take("discover", &head.Discover)
	return head, errors.Join(errs...)
}
