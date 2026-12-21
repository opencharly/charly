package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// closureCallKey is the one key whose call may ask core for the plugin closure: the `box` command,
// whose `validate` prints it (DESIGN §4.6, D-PLUG-6). Any other call is denied (D-PROTO-12).
const closureCallKey = "subcommand:box"

// hostClosureRow answers the host `closure` row: the plugin closure of the call's project as core
// resolved it, one entry per plugin (#ClosureOutput, D-PLUG-6). The project is the one core
// recorded for the call, never one the plugin names; a project that declares no plugin answers an
// empty list.
func hostClosureRow(ctx context.Context, _ []byte, headerJSON []byte) ([]byte, error) {
	var h struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return nil, fmt.Errorf("closure: decode call header: %w", err)
	}
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok || rec.Project == "" {
		return nil, fmt.Errorf("closure: call %q is not a core-issued call with a project (D-PROTO-12)", h.CallID)
	}
	if rec.Key != closureCallKey {
		return nil, fmt.Errorf("closure: call %q serves %s, not %s (D-PROTO-12)", h.CallID, rec.Key, closureCallKey)
	}
	caller := hostCallerFrom(ctx)
	if caller == "" || !hostCallerProvides(caller, rec.Key) {
		return nil, fmt.Errorf("closure: caller %q does not serve the call's key %s", caller, rec.Key)
	}
	root := hostProjectRoot(rec.Project)
	if root == "" {
		return nil, fmt.Errorf("closure: no project root recorded for %s", rec.Project)
	}
	out, err := projectClosure(root)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// projectClosure resolves the plugin closure of the project at root: the plugins the system
// configuration and the project's own documents and imports declare (D-PLUG-4, D-PLUG-5), how each
// runs (D-CORE-4), and whether a word the project writes resolves to it — judged by the one word
// walk, reached through the loader seam (D-VAL-16). One authored walk of the project gives both its
// declarations and its written words; the effective configuration is never read, because it
// already carries the system file merged over the project and would report a system plugin as a
// declaration of the project.
func projectClosure(root string) (spec.ClosureOutput, error) {
	data, err := os.ReadFile(filepath.Join(root, spec.UnifiedFileName))
	if err != nil {
		return spec.ClosureOutput{}, fmt.Errorf("closure: reading %s: %w", root, err)
	}
	lp, err := hostWalkProject(root, data)
	if err != nil {
		return spec.ClosureOutput{}, fmt.Errorf("closure: walking %s: %w", root, err)
	}
	system, err := requireProjectLoader().SystemPlugins()
	if err != nil {
		return spec.ClosureOutput{}, fmt.Errorf("closure: the system configuration: %w", err)
	}
	out, err := closureOf(lp, system, gitRepoSource)
	if err != nil {
		return out, err
	}
	used, err := requireProjectLoader().UsedPlugins(writtenWords(lp), out.Plugin)
	if err != nil {
		return out, fmt.Errorf("closure: %w", err)
	}
	out.Plugin = used
	return out, nil
}

// writtenWords returns the plugin words each document of the walked project writes, keyed by the
// document, as the walk parsed them (#ParsedProject.words), the imports' documents included.
func writtenWords(lp spec.LoadedProject) map[string][]spec.WordUse {
	words := map[string][]spec.WordUse{}
	var collect func(p spec.LoadedProject)
	collect = func(p spec.LoadedProject) {
		for _, d := range p.Docs {
			if len(d.Project.Words) > 0 {
				words[d.SrcLabel] = append(words[d.SrcLabel], d.Project.Words...)
			}
		}
		for _, ns := range p.Namespaces {
			if ns != nil && !ns.Ref {
				collect(ns.Project)
			}
		}
	}
	collect(lp)
	return words
}

// declaredPlugins returns the `plugin:` declarations the documents of one walked project write
// themselves, read from each document's reserved directives — the same decode the walk's
// materialization performs.
func declaredPlugins(p spec.LoadedProject) (map[string]spec.PluginRef, error) {
	decls := map[string]spec.PluginRef{}
	for _, d := range p.Docs {
		if len(d.Directives) == 0 {
			continue
		}
		var sub spec.UnifiedFile
		if err := yaml.Unmarshal(d.Directives, &sub); err != nil {
			return nil, fmt.Errorf("closure: %s: decoding directives: %w", d.SrcLabel, err)
		}
		for name, ref := range sub.Plugin {
			decls[name] = ref
		}
	}
	return decls, nil
}

// systemRoot names the declarations of the system configuration a native package installs in a
// closure entry's `via` path (D-PLUG-5): a system entry reads `[system, <word>]`, so it is never
// the project's own declaration.
const systemRoot spec.Name = "system"

// declaration is one plugin of the closure as the declarations that reach it select it: its word,
// its reference with the digest any path pins (D-PLUG-8), every path of declarations that brought it
// in, and its repository document at that release. It carries no command owner and confers no
// authority: the closure report and a command's grammar and dispatch read the same declarations
// through declarationWalk and decide for themselves.
type declaration struct {
	Word  spec.Name
	Ref   spec.PluginRef
	Paths []occurrence
	doc   pluginRepoDoc
	dir   string
	// Override is true when the declaration's repository is answered by an authorized working tree
	// (D-REF-9) and not by a release: decided once, by the reader, before the declaration is
	// registered, so every consumer of the walk reads the same placement.
	Override bool
}

// scope names where a declaration was written. The displayed path of a declaration does not encode
// it: an import aliased `system` and the system configuration, or an import aliased for a plugin's
// word and that plugin's own document, read the same.
type scope string

const (
	scopeSystem  scope = "system"  // the system configuration a native package installs (D-PLUG-5)
	scopeProject scope = "project" // the project's own documents
	scopeImport  scope = "import"  // an import's documents, under its namespace
	scopePlugin  scope = "plugin"  // a plugin's own repository document
)

// origin is the typed provenance of one occurrence of a declaration, kept beside its displayed path
// and never derived from it: the scope that wrote it, the import namespaces that scope sits under,
// and, for a plugin's own document, the `repo@release` of the plugin that declared it.
type origin struct {
	Scope     scope
	Namespace []spec.Name
	Owner     string
}

// occurrence is one path that reached a declaration, kept distinct before the declarations
// coalesce: the labels the closure report shows, and the origin that wrote it.
type occurrence struct {
	Via    []spec.Name
	Origin origin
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
	ref    spec.PluginRef
	via    []spec.Name
	origin origin
}

// digestPin remembers the digest one `(repo, release)` is pinned by and the path that pinned it.
type digestPin struct {
	digest spec.Digest
	at     []spec.Name
}

// notePin records that the declaration at `at` names key with digest d. Entries that name one
// `(repo, release)` with different digests are a load error naming both paths (D-PLUG-8); an entry
// with no digest adds none and keeps the pin another path gives.
func notePin(pins map[string]digestPin, key string, d spec.Digest, at []spec.Name) error {
	if d == "" {
		return nil
	}
	have, ok := pins[key]
	if !ok {
		pins[key] = digestPin{digest: d, at: at}
		return nil
	}
	if have.digest != d {
		return fmt.Errorf("closure: plugin %s is declared with digest %s at %s and with digest %s at %s",
			key, have.digest, strings.Join(namesOf(have.at), "."), d, strings.Join(namesOf(at), "."))
	}
	return nil
}

func declarationKey(ref spec.PluginRef) (repo, key string) {
	repo, _ = spec.NormalizeRepoSpec(string(ref.Repo))
	return repo, repo + "@" + string(ref.Release)
}

// placedKey names the declaration a reference belongs to and says whether an authorized repository
// override answers its repository. Under an override every reference to the repository resolves to
// the one working tree, whatever release or digest it names (D-REF-9), so all of them share one key
// and none is compared with another's digest; otherwise the key is the repository at its release.
func placedKey(src repoSource, ref spec.PluginRef) (repo, key string, overridden bool, err error) {
	repo, key = declarationKey(ref)
	if src.Override == nil {
		return repo, key, false, nil
	}
	if _, overridden, err = src.Override(repo); err != nil {
		return "", "", false, err
	}
	if overridden {
		key = repo + "@" + overrideKey
	}
	return repo, key, overridden, nil
}

// overrideKey is the release part of the one key every reference to an overridden repository shares.
const overrideKey = "override"

// releaseOf is the reference a declaration records: the repository at its release, or, under an
// override, the repository alone, since no release names the working tree.
func releaseOf(repo string, release spec.Release, overridden bool) spec.PluginRef {
	if overridden {
		return spec.PluginRef{Repo: spec.Repo(repo)}
	}
	return spec.PluginRef{Repo: spec.Repo(repo), Release: release}
}

// rootDeclarations lists the `plugin:` entries the closure starts from, in walk order: the system
// configuration's, then the walked project's own, then each import's under its namespace.
func rootDeclarations(lp spec.LoadedProject, system map[string]spec.PluginRef) ([]pendingDeclaration, error) {
	var roots []pendingDeclaration
	add := func(decls map[string]spec.PluginRef, via []spec.Name, o origin) {
		for _, name := range sortedKeys(decls) {
			roots = append(roots, pendingDeclaration{name: name, ref: decls[name], via: append(append([]spec.Name{}, via...), spec.Name(name)), origin: o})
		}
	}
	add(system, []spec.Name{systemRoot}, origin{Scope: scopeSystem})
	var project func(p spec.LoadedProject, via []spec.Name) error
	project = func(p spec.LoadedProject, via []spec.Name) error {
		decls, err := declaredPlugins(p)
		if err != nil {
			return err
		}
		o := origin{Scope: scopeProject}
		if len(via) > 0 {
			o = origin{Scope: scopeImport, Namespace: append([]spec.Name{}, via...)}
		}
		add(decls, via, o)
		mounts := make([]*spec.NamespaceMount, 0, len(p.Namespaces))
		for _, ns := range p.Namespaces {
			if ns != nil && !ns.Ref {
				mounts = append(mounts, ns)
			}
		}
		sort.Slice(mounts, func(i, j int) bool { return mounts[i].Alias < mounts[j].Alias })
		for _, ns := range mounts {
			if err := project(ns.Project, append(append([]spec.Name{}, via...), spec.Name(ns.Alias))); err != nil {
				return err
			}
		}
		return nil
	}
	if err := project(lp, nil); err != nil {
		return nil, err
	}
	return roots, nil
}

// declarationWalk walks the system configuration's `plugin:`, the walked project's own `plugin:`,
// each import's `plugin:` under its namespace, and, recursively, each plugin's own repository
// document at its release (D-PLUG-4), returning one declaration per `(repo, release)` with every path
// that brought it in (D-PLUG-8). A digest any path pins is kept for the one declaration; entries that
// name one `(repo, release)` with different digests are a load error naming both paths, and one
// among the entries the walk starts from is reported before any repository is read.
func declarationWalk(lp spec.LoadedProject, system map[string]spec.PluginRef, src repoSource) ([]declaration, error) {
	roots, err := rootDeclarations(lp, system)
	if err != nil {
		return nil, err
	}
	pins := map[string]digestPin{}
	for _, r := range roots {
		_, key, overridden, err := placedKey(src, r.ref)
		if err != nil {
			return nil, err
		}
		if overridden {
			continue
		}
		if err := notePin(pins, key, r.ref.Digest, r.via); err != nil {
			return nil, err
		}
	}
	var out []declaration
	index := map[string]int{}
	var expand func(ds []pendingDeclaration) error
	expand = func(ds []pendingDeclaration) error {
		for _, d := range ds {
			repo, key, overridden, err := placedKey(src, d.ref)
			if err != nil {
				return err
			}
			if !overridden {
				if err := notePin(pins, key, d.ref.Digest, d.via); err != nil {
					return err
				}
			}
			if i, seen := index[key]; seen {
				out[i].Paths = append(out[i].Paths, occurrence{Via: d.via, Origin: d.origin})
				continue
			}
			got, err := src.Read(spec.PluginRef{Repo: spec.Repo(repo), Release: d.ref.Release, Digest: pins[key].digest})
			if err != nil {
				return fmt.Errorf("closure: plugin %s: %w", strings.Join(namesOf(d.via), "."), err)
			}
			index[key] = len(out)
			out = append(out, declaration{
				Word:     spec.Name(strings.TrimPrefix(path.Base(repo), "plugin-")),
				Ref:      releaseOf(repo, d.ref.Release, overridden),
				Paths:    []occurrence{{Via: d.via, Origin: d.origin}},
				doc:      got.Doc,
				dir:      got.Dir,
				Override: overridden,
			})
			var own []pendingDeclaration
			for _, name := range sortedKeys(got.Doc.Plugin) {
				own = append(own, pendingDeclaration{
					name:   name,
					ref:    got.Doc.Plugin[name],
					via:    append(append([]spec.Name{}, d.via...), spec.Name(name)),
					origin: origin{Scope: scopePlugin, Namespace: d.origin.Namespace, Owner: key},
				})
			}
			if err := expand(own); err != nil {
				return err
			}
		}
		return nil
	}
	if err := expand(roots); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Override {
			continue
		}
		_, key := declarationKey(out[i].Ref)
		out[i].Ref.Digest = pins[key].digest
	}
	return out, nil
}

// closureOf reports the declarations of declarationWalk as the plugin closure (D-PLUG-4, D-PLUG-8):
// how each runs (D-CORE-4) and which keys its repository document provides. The report is built from
// the walk and adds no authority to it.
func closureOf(lp spec.LoadedProject, system map[string]spec.PluginRef, src repoSource) (spec.ClosureOutput, error) {
	out := spec.ClosureOutput{Plugin: []spec.ClosurePlugin{}}
	decls, err := declarationWalk(lp, system, src)
	if err != nil {
		return out, err
	}
	embedded := embeddedModules()
	for _, d := range decls {
		repo := string(d.Ref.Repo)
		entry := spec.ClosurePlugin{
			Word:    d.Word,
			Repo:    d.Ref.Repo,
			Release: d.Ref.Release,
			Via:     d.viaPaths(),
			Provide: d.doc.provide(),
			Run:     runOf(embedded, repo, string(d.Ref.Release), d.Ref.Digest != ""),
		}
		if d.Override {
			entry.Release = ""
			entry.Override = spec.Text(d.dir)
			entry.Run = "binary"
		}
		out.Plugin = append(out.Plugin, entry)
	}
	return out, nil
}

// embeddedModules maps each module this binary embeds to its version, from the build info.
func embeddedModules() map[string]string {
	mods := map[string]string{}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			mods[d.Path] = d.Version
		}
	}
	return mods
}

// runOf answers how a declared plugin runs (D-CORE-4): in charly's own process only when the binary
// embeds that exact module at that exact release — a plugin candy's module version
// `v0.YYYYDDD.HHMM` is its repository release `vYYYY.DDD.HHMM` — and no declaration of it carries a
// digest, which names the release's image and so is pulled, never matched to an embedded plugin; as
// its own binary otherwise.
func runOf(embedded map[string]string, repo, release string, digested bool) string {
	if digested {
		return "binary"
	}
	word := path.Base(repo)
	module := repo + "/candy/" + word
	if v, ok := embedded[module]; ok && v == moduleVersionOf(release) {
		return "in_process"
	}
	return "binary"
}

// moduleVersionOf turns a release tag `vYYYY.DDD.HHMM` into the plugin candy module's version
// `v0.YYYYDDD.<HHMM as a number>`: a semantic version's patch carries no leading zero, so the
// release `v2026.351.0103` is the module `v0.2026351.103`. Any other tag has no module version
// and matches nothing.
func moduleVersionOf(release string) string {
	parts := strings.Split(strings.TrimPrefix(release, "v"), ".")
	if len(parts) != 3 || len(parts[0]) != 4 || len(parts[1]) != 3 || len(parts[2]) != 4 {
		return ""
	}
	for _, p := range parts {
		if strings.Trim(p, "0123456789") != "" {
			return ""
		}
	}
	patch, _ := strconv.Atoi(parts[2])
	return "v0." + parts[0] + parts[1] + "." + strconv.Itoa(patch)
}

func sortedKeys(m map[string]spec.PluginRef) []string {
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
	Plugin map[string]spec.PluginRef
	Nodes  map[string]yaml.Node
}

// provide lists the `<class>:<word>` keys every node of the document provides, sorted.
func (d pluginRepoDoc) provide() []spec.Key {
	keys := []spec.Key{}
	for _, n := range d.Nodes {
		var node struct {
			Provide map[string]map[string]any `yaml:"provide"`
		}
		if n.Decode(&node) != nil {
			continue
		}
		for class, words := range node.Provide {
			for w := range words {
				keys = append(keys, spec.Key(class+":"+w))
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// repoSource is what the walk is given per invocation: whether an authorized working tree answers a
// repository (D-REF-9), asked before any digest is compared, and the reader of one plugin's
// repository document. A caller holding a verified artifact of a release supplies a reader that
// resolves that document without fetching the repository and compares the artifact's verified index
// with the pin; both answers are the caller's, and the walk consults nothing else.
type repoSource struct {
	// Override answers the working tree an authorized repository override names for repo, if any.
	Override func(repo string) (root string, overridden bool, err error)
	// Read reads one plugin's repository document: the normalized declaration in (repository, release
	// and any digest a path of the walk pins, known before the first read), the document and the
	// directory it came from out.
	Read func(ref spec.PluginRef) (repoRead, error)
}

// repoRead is what a reader answers for one declaration: the document and the directory it came from.
type repoRead struct {
	Doc pluginRepoDoc
	Dir string
}

// gitRepoSource reads each document from the repository's own fetch (D-STORE-3), or from the working
// tree an authorized repository override names.
var gitRepoSource = repoSource{
	Override: repoOverrideRootFor,
	Read: func(ref spec.PluginRef) (repoRead, error) {
		doc, dir, err := pluginRepoDocument(string(ref.Repo), string(ref.Release))
		return repoRead{Doc: doc, Dir: dir}, err
	},
}

// pluginRepoDocument reads a plugin's repository document at a release (or its override tree).
func pluginRepoDocument(repo, release string) (pluginRepoDoc, string, error) {
	dir, err := coreEnsureRepoDownloaded(repo, release)
	if err != nil {
		return pluginRepoDoc{}, "", err
	}
	doc, err := repoDocumentAt(dir, repo, release)
	return doc, dir, err
}

// repoDocumentAt reads the repository document that sits in dir.
func repoDocumentAt(dir, repo, release string) (pluginRepoDoc, error) {
	data, err := os.ReadFile(filepath.Join(dir, spec.UnifiedFileName))
	if err != nil {
		return pluginRepoDoc{}, fmt.Errorf("%s:%s: reading its document: %w", repo, release, err)
	}
	var raw map[string]yaml.Node
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return pluginRepoDoc{}, fmt.Errorf("%s:%s: decoding its document: %w", repo, release, err)
	}
	doc := pluginRepoDoc{Nodes: map[string]yaml.Node{}}
	for k, v := range raw {
		if k == "plugin" {
			if err := v.Decode(&doc.Plugin); err != nil {
				return doc, fmt.Errorf("%s:%s: decoding its plugin: %w", repo, release, err)
			}
			continue
		}
		doc.Nodes[k] = v
	}
	return doc, nil
}

func namesOf(ns []spec.Name) []string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = string(n)
	}
	return s
}
