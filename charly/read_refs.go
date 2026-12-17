package main

// read_refs.go — core's Read stage ref work (DESIGN §11.1 stage 1: "the project root, its
// discover: documents and its import: closure (each fetched into the store by digest) → documents").
// The refs fetch and canonicalization live here, on the spec refs layer directly (spec/refs,
// spec/proc), so the pre-node fetches core makes (an import: ref, --repo, a plugin manifest's
// repository document, a remote candy or image) never depend on a loader plugin's own fetch seam.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/refs"
	"github.com/opencharly/spec/spec"
)

// coreEnsureRepoDownloaded fetches repoPath@version through the spec refs layer and returns the
// local cache directory. CHARLY_REPO_OVERRIDE and an immutable cache hit short-circuit the network;
// a mutable ref (a branch) re-resolves against its current commit through refs.DownloadRepo.
func coreEnsureRepoDownloaded(repoPath, version string) (string, error) {
	if dir, ok, err := proc.RepoOverrideDir(repoPath, os.Getenv(proc.RepoOverrideEnv)); err != nil {
		return "", err
	} else if ok {
		return dir, nil
	}
	cached, err := refs.IsRepoCached(repoPath, version)
	if err != nil {
		return "", err
	}
	if cached && !refs.IsMutableRef(version) {
		return refs.RepoCachePath(repoPath, version)
	}
	return refs.DownloadRepo(repoPath, version)
}

// coreCanonicalRef resolves one `import:` ref — a local path, or `@host/org/repo[/sub/path]:version`
// — to its stable cache key and on-disk path: a remote ref is fetched through the cache first; a
// local ref resolves to its absolute path, which is both key and path.
func coreCanonicalRef(ref, baseDir string) (key, path string, err error) {
	if strings.HasPrefix(ref, "@") {
		parsed := spec.ParseRemoteRef(ref)
		version := parsed.Version
		if version == "" {
			branch, e := gitClient().DefaultBranch(refs.RepoGitURL(parsed.RepoPath))
			if e != nil {
				return "", "", fmt.Errorf("resolving default branch for %s: %w", parsed.RepoPath, e)
			}
			version = branch
		}
		cachePath, e := coreEnsureRepoDownloaded(parsed.RepoPath, version)
		if e != nil {
			return "", "", fmt.Errorf("downloading remote ref %q: %w", ref, e)
		}
		return parsed.RepoPath + "@" + version + "/" + parsed.SubPath,
			filepath.Join(cachePath, parsed.SubPath), nil
	}
	p := ref
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, ref)
	}
	abs, e := filepath.Abs(p)
	if e != nil {
		return "", "", fmt.Errorf("resolving %s: %w", ref, e)
	}
	return abs, abs, nil
}

// coreResolveProjectRepo turns a `--repo` spec ("owner/repo", "owner/repo@ref", a host-qualified
// repo) into a local cache path the caller can chdir into.
func coreResolveProjectRepo(repoSpec string) (string, error) {
	if repoSpec == "" {
		return "", fmt.Errorf("empty --repo spec")
	}
	repoPath, version := spec.NormalizeRepoSpec(repoSpec)
	if repoPath == "" {
		return "", fmt.Errorf("invalid --repo spec %q", repoSpec)
	}
	if version == "" {
		branch, err := gitClient().DefaultBranch(refs.RepoGitURL(repoPath))
		if err != nil {
			return "", fmt.Errorf("resolving default branch for %s: %w", repoPath, err)
		}
		version = branch
	}
	return coreEnsureRepoDownloaded(repoPath, version)
}

// repoVer is one (repo, git-tag/version) fetch coordinate.
type repoVer struct{ repo, ver string }

// remoteRefCollector accumulates the reachability-scoped remote-ref walk's fetch set and the
// scope labels that named each ref.
type remoteRefCollector struct {
	pairs           map[repoVer]map[string]bool
	referrers       map[repoVer]map[string][]string
	defaultBranches map[string]string
	digests         map[repoVer]string
	walkedPlugin    map[repoVer]bool
}

func newRemoteRefCollector() *remoteRefCollector {
	return &remoteRefCollector{
		pairs:           make(map[repoVer]map[string]bool),
		referrers:       make(map[repoVer]map[string][]string),
		defaultBranches: make(map[string]string),
		digests:         map[repoVer]string{},
		walkedPlugin:    map[repoVer]bool{},
	}
}

// addRef records that `scope` names `ref`; a remote candy ref with no version resolves to the
// repository's default branch (a mutable ref that re-resolves per access).
func (rc *remoteRefCollector) addRef(ref, scope string) error {
	if !spec.IsRemoteCandyRefString(ref) {
		return nil
	}
	parsed := spec.ParseRemoteRef(ref)
	version, err := rc.versionFor(parsed, scope)
	if err != nil {
		return err
	}
	key := repoVer{parsed.RepoPath, version}
	bareRef := spec.BareCandyRef(ref)
	if rc.pairs[key] == nil {
		rc.pairs[key] = make(map[string]bool)
	}
	rc.pairs[key][bareRef] = true
	if rc.referrers[key] == nil {
		rc.referrers[key] = make(map[string][]string)
	}
	rc.referrers[key][bareRef] = appendUnique(rc.referrers[key][bareRef], scope)
	return nil
}

func (rc *remoteRefCollector) versionFor(parsed *spec.ParsedRef, scope string) (string, error) {
	if parsed.Version != "" {
		return parsed.Version, nil
	}
	if branch, ok := rc.defaultBranches[parsed.RepoPath]; ok {
		return branch, nil
	}
	branch, err := gitClient().DefaultBranch(refs.RepoGitURL(parsed.RepoPath))
	if err != nil {
		return "", fmt.Errorf("%s: cannot resolve default branch for %s: %w", scope, parsed.RepoPath, err)
	}
	rc.defaultBranches[parsed.RepoPath] = branch
	fmt.Fprintf(os.Stderr, "Resolved @%s -> %s (default branch)\n", parsed.RepoPath, branch)
	return branch, nil
}

// boxWalker visits every enabled box and every explicitly requested namespace-qualified target,
// following base and builder edges.
type boxWalker struct {
	rc           *remoteRefCollector
	opts         spec.ResolveOpts
	collected    map[*spec.Config]map[string]bool
	boxScopeRefs map[string][]string
}

func (w *boxWalker) walk(c *spec.Config, nsPath, name string) error {
	qualified := joinScopeName(nsPath, name)
	scope := spec.BoxScope(qualified)
	seen := w.collected[c]
	if seen == nil {
		seen = map[string]bool{}
		w.collected[c] = seen
	}
	if seen[qualified] {
		return nil
	}
	seen[qualified] = true
	img, ok := c.BoxConfig(name)
	if !ok {
		return nil
	}
	for _, candyRef := range img.Require {
		if err := w.rc.addRef(candyRef, scope); err != nil {
			return err
		}
		w.boxScopeRefs[scope] = append(w.boxScopeRefs[scope], candyRef)
	}
	edges := []string{}
	if img.From != "" {
		edges = append(edges, string(img.From))
	}
	if len(img.Require) > 0 {
		edges = append(edges, spec.EffectiveBuilderForBox(c, name, img).AllBuilder()...)
	}
	for _, ref := range edges {
		if _, tc, ok := c.ResolveBoxRef(ref); ok {
			if err := w.walk(tc, joinScopeName(nsPath, nsPrefix(ref)), spec.LeafName(ref)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (rc *remoteRefCollector) walkConfig(cfg *spec.Config, opts spec.ResolveOpts) (map[string][]string, error) {
	w := &boxWalker{rc: rc, opts: opts, collected: map[*spec.Config]map[string]bool{}, boxScopeRefs: map[string][]string{}}
	for _, imgName := range cfg.AllBoxNames() {
		img, _ := cfg.BoxConfig(imgName)
		if !img.IsEnabled() && !opts.ShouldIncludeDisabled(imgName) {
			continue
		}
		if err := w.walk(cfg, "", imgName); err != nil {
			return nil, err
		}
	}
	for _, name := range opts.RequestedBoxes {
		if _, _, qualified := spec.SplitNamespaceRef(name); !qualified {
			continue
		}
		if _, tc, ok := cfg.ResolveBoxRef(name); ok {
			if err := w.walk(tc, nsPrefix(name), spec.LeafName(name)); err != nil {
				return nil, err
			}
		}
	}
	if err := rc.collectLocalTemplates(cfg, "", ancestorStack[*spec.Config]{}); err != nil {
		return nil, err
	}
	return w.boxScopeRefs, nil
}

func (rc *remoteRefCollector) collectLocalTemplates(c *spec.Config, nsPath string, ancestors ancestorStack[*spec.Config]) error {
	if c == nil {
		return nil
	}
	leave, ok := ancestors.enter(c)
	if !ok {
		return nil
	}
	defer leave()
	for tplName, body := range c.Local {
		r, rerr := resolveLocalViaPlugin(body)
		if rerr != nil {
			return fmt.Errorf("resolving kind:local template %q: %w", tplName, rerr)
		}
		if r == nil {
			continue
		}
		scope := spec.KindLocalScope(joinScopeName(nsPath, tplName))
		for _, candyRef := range r.Candy {
			if err := rc.addRef(candyRef, scope); err != nil {
				return err
			}
		}
	}
	for alias, sub := range c.Namespaces {
		if err := rc.collectLocalTemplates(sub, joinScopeName(nsPath, alias), ancestors); err != nil {
			return err
		}
	}
	return nil
}

func (rc *remoteRefCollector) walkLayers(layers map[string]spec.CandyReader, boxScopeRefs map[string][]string) error {
	layerScopes := buildLayerScopeIndex(layers, boxScopeRefs)
	for candyName, layer := range layers {
		scopes := layerScopes[candyName]
		if len(scopes) == 0 {
			scopes = []string{spec.LayerScope(candyName)}
		}
		for _, dep := range layer.GetRequire() {
			for _, scope := range scopes {
				if err := rc.addRef(dep.Raw, scope); err != nil {
					return err
				}
			}
		}
		for _, ref := range layer.GetIncludedCandy() {
			for _, scope := range scopes {
				if err := rc.addRef(ref.Raw, scope); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// pluginClosureWalker walks the project's `plugin:` declarations recursively (D-PLUG-4), one scope
// per declaration.
type pluginClosureWalker struct {
	rc       *remoteRefCollector
	declared map[*spec.Config]bool
}

func (pw *pluginClosureWalker) declarePlugins(plugins map[string]spec.PluginRef, ns string) error {
	for name, p := range plugins {
		repo, _ := spec.NormalizeRepoSpec(string(p.Repo))
		key := repoVer{repo, string(p.Release)}
		if other := pw.rc.digests[key]; other != "" && p.Digest != "" && other != string(p.Digest) {
			return fmt.Errorf("plugin %s%s: %s:%s is declared with two digests, %s and %s", ns, name, repo, p.Release, other, p.Digest)
		}
		if p.Digest != "" {
			pw.rc.digests[key] = string(p.Digest)
		}
		refStr := fmt.Sprintf("@%s/candy/%s:%s", repo, path.Base(repo), p.Release)
		if err := pw.rc.addRef(refStr, "plugin="+ns+name); err != nil {
			return err
		}
		if pw.rc.walkedPlugin[key] {
			continue
		}
		pw.rc.walkedPlugin[key] = true
		own, err := pluginDocumentPlugins(repo, string(p.Release))
		if err != nil {
			return fmt.Errorf("plugin %s%s: %w", ns, name, err)
		}
		if err := pw.declarePlugins(own, ns+name+"."); err != nil {
			return err
		}
	}
	return nil
}

func (pw *pluginClosureWalker) declare(c *spec.Config, ns string) error {
	if c == nil || pw.declared[c] {
		return nil
	}
	pw.declared[c] = true
	if err := pw.declarePlugins(c.Plugin, ns); err != nil {
		return err
	}
	for n, sub := range c.Namespaces {
		if err := pw.declare(sub, ns+n+"."); err != nil {
			return err
		}
	}
	return nil
}

// coreCollectRemoteRefsOpts collects every unique remote ref reachable from cfg's build/deploy
// targets, local templates, layer require/candy manifests and the project's plugin closure.
// Different candies from the same repo can use different versions; only the same bare ref at
// conflicting versions is an error (reported downstream by the per-scope arbiter). Returns one
// RemoteDownload per distinct (repo, version).
func coreCollectRemoteRefsOpts(cfg *spec.Config, layers map[string]spec.CandyReader, opts spec.ResolveOpts) ([]spec.RemoteDownload, error) {
	rc := newRemoteRefCollector()
	boxScopeRefs := map[string][]string{}
	if cfg != nil {
		var err error
		if boxScopeRefs, err = rc.walkConfig(cfg, opts); err != nil {
			return nil, err
		}
	}
	if err := rc.walkLayers(layers, boxScopeRefs); err != nil {
		return nil, err
	}
	for _, ec := range opts.ExtraCandyRefs {
		if err := rc.addRef(ec.Ref, ec.Scope); err != nil {
			return nil, err
		}
	}
	pw := &pluginClosureWalker{rc: rc, declared: map[*spec.Config]bool{}}
	if err := pw.declare(cfg, ""); err != nil {
		return nil, err
	}
	return rc.result(), nil
}

// result emits one RemoteDownload per distinct (repo, version) and warms the git cache for them.
func (rc *remoteRefCollector) result() []spec.RemoteDownload {
	result := make([]spec.RemoteDownload, 0, len(rc.pairs))
	for key, refSet := range rc.pairs {
		refList := make([]string, 0, len(refSet))
		for ref := range refSet {
			refList = append(refList, ref)
		}
		result = append(result, spec.RemoteDownload{
			RepoPath:     key.repo,
			Version:      key.ver,
			Digest:       rc.digests[key],
			Refs:         refList,
			RefReferrers: rc.referrers[key],
		})
	}
	if len(rc.pairs) > 0 {
		var repos []string
		seen := map[string]bool{}
		for key := range rc.pairs {
			if !seen[key.repo] {
				seen[key.repo] = true
				repos = append(repos, refs.RepoGitURL(key.repo))
			}
		}
		gitClient().WarmUp(repos, os.Stderr)
	}
	return result
}

// pluginDocumentPlugins reads the `plugin:` of a plugin's own repository document at a release:
// what that plugin declares for itself, the next step of the plugin closure (D-PLUG-4).
func pluginDocumentPlugins(repo, release string) (map[string]spec.PluginRef, error) {
	dir, err := coreEnsureRepoDownloaded(repo, release)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "charly.yml"))
	if err != nil {
		return nil, fmt.Errorf("%s:%s: reading its document: %w", repo, release, err)
	}
	var doc struct {
		Plugin map[string]spec.PluginRef `yaml:"plugin"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s:%s: decoding its plugin: %w", repo, release, err)
	}
	return doc.Plugin, nil
}

// appendUnique appends s to list unless it is already present.
func appendUnique(list []string, s string) []string {
	for _, existing := range list {
		if existing == s {
			return list
		}
	}
	return append(list, s)
}

// nsPrefix returns the namespace-path portion of a (possibly qualified) ref — everything before
// the final "." — or "" for a bare ref.
func nsPrefix(ref string) string {
	if i := strings.LastIndexByte(ref, '.'); i > 0 {
		return ref[:i]
	}
	return ""
}

// joinScopeName composes a namespace path with a leaf name, so a box visited through an import
// keeps its fully-qualified identity.
func joinScopeName(nsPath, leaf string) string {
	if nsPath == "" || leaf == "" {
		return nsPath + leaf
	}
	return nsPath + "." + leaf
}

// ancestorStack is the path-scoped cycle guard for a walk of a cyclic Config/Namespace graph: a
// node already on the current path is a back-edge; a node reached by a second path still walks.
type ancestorStack[T comparable] map[T]bool

func (a ancestorStack[T]) enter(v T) (leave func(), ok bool) {
	if a[v] {
		return nil, false
	}
	a[v] = true
	return func() { delete(a, v) }, true
}

// buildLayerScopeIndex resolves, for every candy in the flat project candy set, the set of box
// scopes whose candy closure reaches it.
func buildLayerScopeIndex(layers map[string]spec.CandyReader, boxScopeRefs map[string][]string) map[string][]string {
	members := map[string]map[string]bool{}
	scopes := make([]string, 0, len(boxScopeRefs))
	for scope := range boxScopeRefs {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		visited := map[string]bool{}
		var walk func(ref string)
		walk = func(ref string) {
			name := spec.BareCandyRef(ref)
			if name == "" || visited[name] {
				return
			}
			visited[name] = true
			if members[name] == nil {
				members[name] = map[string]bool{}
			}
			members[name][scope] = true
			layer, ok := layers[name]
			if !ok {
				return
			}
			for _, dep := range layer.GetIncludedCandy() {
				walk(dep.Raw)
			}
			for _, dep := range layer.GetRequire() {
				walk(dep.Raw)
			}
		}
		for _, ref := range boxScopeRefs[scope] {
			walk(ref)
		}
	}
	out := make(map[string][]string, len(members))
	for name, set := range members {
		labels := make([]string, 0, len(set))
		for s := range set {
			labels = append(labels, s)
		}
		sort.Strings(labels)
		out[name] = labels
	}
	return out
}
