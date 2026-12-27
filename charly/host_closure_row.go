package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// hostClosureRow answers the host `closure` row: the plugin closure of the call's project as core
// resolved it, one entry per plugin (#ClosureOutput, D-PLUG-6). The project is the one this process
// loaded, never one the plugin names; a project that declares no plugin answers an empty list.
func hostClosureRow(ctx context.Context, _ []byte, headerJSON []byte) ([]byte, error) {
	call, err := servedCall(ctx, "closure", headerJSON)
	if err != nil {
		return nil, err
	}
	if err := call.permit("closure", spec.MethodPermits["closure"], ""); err != nil {
		return nil, err
	}
	project, err := projectOf(call.Context).valid("closure")
	if err != nil {
		return nil, err
	}
	out, err := project.closure()
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// declaration is one plugin of the closure, a repository at a rev: its word, the tags that reached
// it, every path of declarations that brought it in (D-PLUG-8), and its repository document at that
// rev. It carries no command owner and confers no authority: the closure report and a command's
// grammar and dispatch read the same declarations through declarationWalk and decide for themselves.
type declaration struct {
	Word  spec.Name
	Repo  string
	Rev   spec.Rev
	Tags  []spec.RepositoryTag
	Paths []occurrence
	// Module is the Go module its document states, which its describe reply must equal (D-PROTO-5).
	Module spec.Module
	doc    pluginRepoDoc
	dir    string
	tree   fs.FS
	// Override is true when the declaration's repository is answered by an authorized working tree
	// (D-REF-9), which has no rev and no tag: decided once, before the declaration is registered, so
	// every consumer of the walk reads the same placement.
	Override bool
}

// scope names where a declaration was written. The displayed path of a declaration does not encode
// it: an import aliased for a plugin's word and that plugin's own document read the same.
type scope string

const (
	scopeProject scope = "project" // the project's own documents
	scopeImport  scope = "import"  // an import's documents, under its namespace
	scopePlugin  scope = "plugin"  // a plugin's own repository document
)

// origin is the typed provenance of one occurrence of a declaration, kept beside its displayed path
// and never derived from it: the scope that wrote it, the import namespaces that scope sits under,
// and, for a plugin's own document, the `repo@rev` of the plugin that declared it.
type origin struct {
	Scope     scope
	Namespace []spec.Name
	Project   *project // whose documents, or whose plugin's, declare it
	Owner     string
}

// occurrence is one path that reached a declaration, kept distinct before the declarations
// coalesce: the labels the closure report shows, and the origin that wrote it.
type occurrence struct {
	Via    []spec.Name
	Origin origin
}

// key is the declaration's identity: every reference to an overridden repository shares one.
func (d declaration) key() string {
	if d.Override {
		return pluginKey(d.Repo, overrideKey)
	}
	return pluginKey(d.Repo, string(d.Rev))
}

// declaredByPlugin reports whether another plugin's own document brought the plugin in: its declarer
// uses it (D-PLUG-6).
func (d declaration) declaredByPlugin() bool {
	return slices.ContainsFunc(d.Paths, func(o occurrence) bool { return o.Origin.Scope == scopePlugin })
}

// viaPaths returns the labels of every occurrence, as the closure report states them.
func (d declaration) viaPaths() [][]spec.Name {
	paths := make([][]spec.Name, 0, len(d.Paths))
	for _, o := range d.Paths {
		paths = append(paths, o.Via)
	}
	return paths
}

// pendingDeclaration is one `plugin:` entry found at a path, before its repository is read.
type pendingDeclaration struct {
	name   string
	ref    spec.RepositoryRef
	via    []spec.Name
	origin origin
	at     string // the document and the line a project writes it at
}

// parseReference splits a repository reference (D-REF-3) into the repository, as a fetch names it,
// and the tag or rev it is addressed by.
func parseReference(ref spec.RepositoryRef) (repo, at string, err error) {
	rest, ok := strings.CutPrefix(string(ref), "@")
	i := strings.LastIndexByte(rest, ':')
	if !ok || i <= 0 || i == len(rest)-1 {
		return "", "", fmt.Errorf("%q is not a repository reference '@<host>/<owner>/<name>:<tag or rev>'", ref)
	}
	repo, _ = spec.NormalizeRepoSpec(rest[:i])
	return repo, rest[i+1:], nil
}

// lostPlugin is a declaration whose plugin cannot be read: its repository, if the entry names one, the name its
// words have (D-PLUG-1), where it is declared, and why.
type lostPlugin struct {
	Repo   string
	Word   spec.Name
	Origin origin
	Err    error
}

// overrideKey is the rev part of the one key every reference to an overridden repository shares.
const overrideKey = "override"

// rootDeclarations lists the `plugin:` entries the closure starts from, in walk order: the root project's
// own, then each import's under its namespace. A project two namespaces reach is listed at the first.
func rootDeclarations(scopes []*projectScope) []pendingDeclaration {
	var roots []pendingDeclaration
	for _, s := range scopes {
		o := origin{Scope: scopeProject, Project: s.Project}
		if len(s.Namespace) > 0 {
			o = origin{Scope: scopeImport, Namespace: s.Namespace, Project: s.Project}
		}
		for _, name := range sortedKeys(s.Project.Head.Plugin) {
			at := fmt.Sprintf("%s:%d: ", filepath.Join(s.Project.Dir, s.Project.Files[0].Name), s.Project.Head.PluginLine[name])
			roots = append(roots, pendingDeclaration{name: name, ref: s.Project.Head.Plugin[name], via: append(slices.Clone(s.Namespace), spec.Name(name)), origin: o, at: at})
		}
	}
	return roots
}

// prepare gets the repositories of several references at the same time. What is no reference is left to the
// caller that reads it, which says so.
func (s repoSource) prepare(refs iter.Seq[spec.RepositoryRef]) {
	var named []repository.Reference
	for ref := range refs {
		if repo, at, err := parseReference(ref); err == nil {
			named = append(named, repository.Reference{Repo: repo, At: at})
		}
	}
	if s.Prepare != nil && len(named) != 0 {
		s.Prepare(named)
	}
}

// declarationWalk walks the root project's own `plugin:`, each import's under its namespace, and, recursively, each plugin's own repository
// document at its rev (D-PLUG-4), returning one declaration per `(repo, rev)` with every tag and
// path that brought it in (D-PLUG-8). Every reference to an overridden repository is the one working
// tree, whatever it names (D-REF-9). A plugin that cannot be read is among the lost ones, and the walk goes on.
func declarationWalk(scopes []*projectScope, src repoSource) (out []declaration, lost []lostPlugin) {
	index := map[string]int{}   // `repo@rev` to its declaration
	read := map[string]string{} // `repo:tag or rev` to the key it resolved to
	var expand func(ds []pendingDeclaration)
	expand = func(ds []pendingDeclaration) {
		src.prepare(func(yield func(spec.RepositoryRef) bool) {
			for _, d := range ds {
				if !yield(d.ref) {
					return
				}
			}
		})
		for _, d := range ds {
			lose := func(repo string, err error) {
				word := spec.Name(d.name)
				if repo != "" {
					word = pluginWord(repo)
				}
				lost = append(lost, lostPlugin{Repo: repo, Word: word, Origin: d.origin, Err: err})
			}
			repo, at, err := parseReference(d.ref)
			if err != nil {
				lose("", otherForm("plugin", fmt.Errorf("%sclosure: plugin %s: %w", d.at, strings.Join(namesOf(d.via), "."), err)))
				continue
			}
			if want := pluginWord(repo); spec.Name(d.name) != want {
				lose(repo, fmt.Errorf("closure: plugin %s: the entry of %s is written `%s:`, the name of its repository (D-PLUG-4)", strings.Join(namesOf(d.via), "."), repo, want))
				continue
			}
			overridden := false
			if src.Override != nil {
				if _, overridden, err = src.Override(repo); err != nil {
					lose(repo, err)
					continue
				}
			}
			if overridden {
				at = overrideKey
			}
			key, seen := read[repo+":"+at]
			var got repoRead
			if !seen {
				if got, err = src.Read(repo, at); err != nil {
					lose(repo, fmt.Errorf("closure: plugin %s: %w", strings.Join(namesOf(d.via), "."), err))
					continue
				}
				key = pluginKey(repo, string(got.Rev))
				if overridden {
					key = pluginKey(repo, overrideKey)
				}
				read[repo+":"+at] = key
			}
			i, known := index[key]
			if !known {
				i = len(out)
				index[key] = i
				out = append(out, declaration{
					Word:     pluginWord(repo),
					Repo:     repo,
					Rev:      got.Rev,
					Module:   got.Doc.Module,
					doc:      got.Doc,
					dir:      got.Dir,
					tree:     got.Tree,
					Override: overridden,
				})
			}
			out[i].Paths = append(out[i].Paths, occurrence{Via: d.via, Origin: d.origin})
			if !overridden && at != string(out[i].Rev) && !slices.Contains(out[i].Tags, spec.RepositoryTag(at)) {
				out[i].Tags = append(out[i].Tags, spec.RepositoryTag(at))
				slices.Sort(out[i].Tags)
			}
			if known {
				continue
			}
			own := make([]pendingDeclaration, 0, len(got.Doc.Plugin))
			for _, name := range sortedKeys(got.Doc.Plugin) {
				own = append(own, pendingDeclaration{
					name:   name,
					ref:    got.Doc.Plugin[name],
					via:    append(append([]spec.Name{}, d.via...), spec.Name(name)),
					origin: origin{Scope: scopePlugin, Namespace: d.origin.Namespace, Project: d.origin.Project, Owner: key},
				})
			}
			expand(own)
		}
	}
	expand(rootDeclarations(scopes))
	return out, lost
}

// pluginKey is the identity of a plugin: its repository at a rev (D-PROTO-4).
func pluginKey(repo, rev string) string { return repo + "@" + rev }

// pluginWord is the word a plugin repository is named for (D-PLUG-1).
func pluginWord(repo string) spec.Name {
	return spec.Name(strings.TrimPrefix(path.Base(repo), "plugin-"))
}

// reportedRepo is a repository as the closure report writes it, `<owner>/<name>` on GitHub.
func reportedRepo(repo string) spec.Repo { return spec.Repo(strings.TrimPrefix(repo, "github.com/")) }

func sortedKeys(m map[string]spec.RepositoryRef) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// pluginRepoDoc is what the closure reads from a plugin's repository document: the plugins it
// declares for itself and the registry keys its nodes provide.
type pluginRepoDoc struct {
	Dir      string // of the document that states the plugin, below the repository
	Plugin   map[string]spec.RepositoryRef
	Module   spec.Module
	Keys     []spec.Key
	APIs     []spec.Word                 // what its candy needs or uses under `api:` (D-CAP-5)
	Rows     []spec.Word                 // and under `host:` (D-ROLE-7)
	Secrets  map[spec.Name]spec.HostPath // and under `secret:` (D-CAP-10)
	Packages candyPackages               // the OS packages it runs on (D-CANDY-6)
}

// pluginManifest is what a node says of the plugin it is: its Go module, its keys and the apis it calls.
type pluginManifest struct {
	Need    map[string]yaml.Node      `yaml:"need"`
	Use     map[string]yaml.Node      `yaml:"use"`
	Module  spec.Module               `yaml:"module"`
	Provide map[string]map[string]any `yaml:"provide"`
}

// manifestOf reads the manifest of a node; a node of another shape has none.
func manifestOf(n yaml.Node) pluginManifest {
	var m pluginManifest
	if n.Decode(&m) != nil {
		return pluginManifest{}
	}
	return m
}

// provideOf lists the `<class>:<word>` keys one node provides, sorted; a node of another shape
// provides none.
func provideOf(n yaml.Node) []spec.Key {
	var keys []spec.Key
	for class, words := range manifestOf(n).Provide {
		for w := range words {
			keys = append(keys, spec.Key(class+":"+w))
		}
	}
	slices.Sort(keys)
	return keys
}

// repoSource is what the walk is given per invocation: whether an authorized working tree answers a
// repository (D-REF-9) and the reader of one plugin's repository document. A caller holding a
// verified artifact of a rev supplies a reader that resolves that document without fetching the
// repository; both answers are the caller's, and the walk consults nothing else.
type repoSource struct {
	// Override answers the working tree an authorized repository override names for repo, if any.
	Override func(repo string) (root string, overridden bool, err error)
	// Prepare gets the repositories of several references at the same time, before Read is asked for each.
	Prepare func(refs []repository.Reference)
	// Read reads one plugin's repository document at a tag or a rev: the rev it resolved to, the
	// document and the directory it came from. An overridden repository has no rev.
	Read func(repo, at string) (repoRead, error)
}

// repoRead is what a reader answers for one reference.
type repoRead struct {
	Rev  spec.Rev
	Doc  pluginRepoDoc
	Dir  string
	Tree fs.FS
}

// gitRepoSource reads each document from the repository's own fetch (D-STORE-3), or from the working
// tree an authorized repository override names. A fetch ends with ctx.
func gitRepoSource(ctx context.Context) repoSource {
	return repoSource{
		Override: repoOverrideRootFor,
		Prepare:  func(refs []repository.Reference) { prepareRepositories(ctx, refs) },
		Read: func(repo, at string) (repoRead, error) {
			dir, rev, err := repositoryFiles(ctx, repo, at)
			if err != nil {
				return repoRead{}, err
			}
			doc, err := repoDocumentAt(dir, repo, at)
			return repoRead{Rev: rev, Doc: doc, Dir: dir, Tree: os.DirFS(dir)}, err
		},
	}
}

// repoDocumentAt reads the repository document that sits in dir.
func repoDocumentAt(dir, repo, release string) (pluginRepoDoc, error) {
	return readRepoDocument(os.DirFS(dir), repo+":"+release)
}

// readRepoDocument reads what a repository says of its plugin: the root document and every document
// its `discover:` names, from a checkout and from the files the binary carries alike. label names the
// repository in an error.
func readRepoDocument(tree fs.FS, label string) (pluginRepoDoc, error) {
	doc := pluginRepoDoc{Dir: "."}
	discover, err := doc.read(tree, spec.UnifiedFileName, label)
	if err != nil {
		return doc, err
	}
	paths, err := discoveredDocuments(tree, discover)
	if err != nil {
		return doc, fmt.Errorf("%s: %w", label, err)
	}
	for _, p := range paths {
		if p == spec.UnifiedFileName {
			continue
		}
		if _, err := doc.read(tree, p, label); err != nil {
			return doc, err
		}
	}
	slices.Sort(doc.Keys)
	return doc, nil
}

// read adds what the document at name says of the plugin, and answers its `discover:`. The directives
// of a repository are those of its root document, and a node that is no plugin says nothing here.
func (d *pluginRepoDoc) read(tree fs.FS, name, label string) ([]string, error) {
	at := label + ": " + name
	data, err := fs.ReadFile(tree, name)
	if err != nil {
		return nil, fmt.Errorf("%s: reading its document: %w", label, err)
	}
	root, err := readYAML(at, data)
	if err != nil {
		return nil, err
	}
	var raw map[string]yaml.Node
	if err := root.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%s: decoding: %w", at, err)
	}
	var discover []string
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		v := raw[k]
		if name == spec.UnifiedFileName && (k == "plugin" || k == "discover") {
			into := any(&d.Plugin)
			if k == "discover" {
				into = &discover
			}
			if err := v.Decode(into); err != nil {
				return nil, fmt.Errorf("%s: decoding its %s: %w", at, k, err)
			}
			continue
		}
		m := manifestOf(v).Module
		if m == "" {
			continue
		}
		if d.Module != "" && d.Module != m {
			return nil, fmt.Errorf("%s: node %q names the module %s and another node names %s, and a repository holds one plugin", at, k, m, d.Module)
		}
		if d.Packages, err = packagesOf(v); err != nil {
			return nil, fmt.Errorf("%s: decoding the packages of %s: %w", at, k, err)
		}
		d.Module, d.Dir = m, path.Dir(name)
		d.Keys = append(d.Keys, provideOf(v)...)
		d.APIs = append(d.APIs, listedUnder(v, "api")...)
		d.Rows = append(d.Rows, listedUnder(v, "host")...)
		for name, src := range secretsOf(v) {
			if d.Secrets == nil {
				d.Secrets = map[spec.Name]spec.HostPath{}
			}
			d.Secrets[name] = src
		}
	}
	return discover, nil
}

// discoveredDocuments lists every document the entries of a `discover:` reach, sorted, each once (D-LOAD-7).
func discoveredDocuments(tree fs.FS, dirs []string) ([]string, error) {
	var out []string
	for _, dir := range dirs {
		root := path.Clean(dir)
		if dir == "" || !fs.ValidPath(root) {
			return nil, fmt.Errorf("discover %q: not a path below the repository", dir)
		}
		reached, err := documentsIn(tree, root)
		if err != nil {
			return nil, fmt.Errorf("discover %q: %w", dir, err)
		}
		if len(reached) == 0 {
			return nil, fmt.Errorf("discover %q: reaches no %s of this project (D-LOAD-7)", dir, spec.UnifiedFileName)
		}
		out = append(out, reached...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// documentsIn lists the documents of a project in the directory root and below it.
func documentsIn(tree fs.FS, root string) ([]string, error) {
	for at := root; at != "."; at = path.Dir(at) {
		if within, err := ofProject(tree, at); err != nil || !within {
			return nil, err
		}
	}
	var out []string
	err := fs.WalkDir(tree, root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.IsDir() {
			if e.Name() == spec.UnifiedFileName && e.Type().IsRegular() {
				out = append(out, p)
			}
			return nil
		}
		if within, err := ofProject(tree, p); err != nil || !within {
			return cmp.Or(err, fs.SkipDir)
		}
		return nil
	})
	return out, err
}

// ofProject says whether dir is a directory of the project tree holds: no link, and not the root of another
// project, which its own document says with `repo:`.
func ofProject(tree fs.FS, dir string) (bool, error) {
	if dir == "." {
		return true, nil
	}
	if at, err := fs.Lstat(tree, dir); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || err == nil && !at.IsDir() {
		return false, nil
	} else if err != nil {
		return false, err
	}
	name := path.Join(dir, spec.UnifiedFileName)
	if at, err := fs.Lstat(tree, name); errors.Is(err, fs.ErrNotExist) || err == nil && !at.Mode().IsRegular() {
		return true, nil
	} else if err != nil {
		return false, err
	}
	data, err := fs.ReadFile(tree, name)
	if err != nil {
		return false, err // it may be the root of another project
	}
	head, _ := readHead(data) // the parse of the document reports what is wrong with it
	return !head.Root, nil
}

func namesOf(ns []spec.Name) []string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = string(n)
	}
	return s
}

// listedUnder are the words a node needs or uses of a capability type.
func listedUnder(n yaml.Node, capability string) []spec.Word {
	var listed []spec.Word
	m := manifestOf(n)
	for _, written := range []map[string]yaml.Node{m.Need, m.Use} {
		var words map[string]yaml.Node
		if entry, ok := written[capability]; !ok || entry.Decode(&words) != nil {
			continue
		}
		for _, word := range slices.Sorted(maps.Keys(words)) {
			listed = append(listed, spec.Word(word))
		}
	}
	return listed
}
