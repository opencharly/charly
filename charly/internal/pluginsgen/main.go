// Command pluginsgen emits the compiled-in plugin wiring from a charly.yml's
// `compiled_plugins:` list: charly/plugins_generated.go (one registerCompiledPlugin
// call per plugin candy) AND the repo-root go.work (a `use` directive per candy, so
// `go build ./charly` resolves the candy imports in plugins_generated.go).
//
// It is the in-proc-placement counterpart of the out-of-process plugin loader:
// `compiled_plugins:` selects which plugin candies are COMPILED INTO this charly
// binary; everything else still loads out-of-process over gRPC when referenced (the
// coexist path). "which plugins are in the binary" is therefore a normal
// candy-inclusion choice, expressed in charly.yml.
//
// It imports only the stdlib + go.yaml.in/yaml/v4 + spec/refs (the contract module's
// standalone fetch) and NEVER imports the candy modules (it string-templates their
// import paths from each compiled plugin's module path — github.com/opencharly/<name>/
// candy/<name>, the standalone convention), so it builds and runs without a pre-built
// charly and without the candy modules resolving — which is what lets `scripts/bootstrap-charly.sh`
// run it BEFORE the `go build` that needs go.work (dodging the chicken-and-egg). Run it
// with GOWORK=off so a stale go.work can't fail workspace load before regeneration.
//
// STANDALONE SHAPE (the candy de-submodule cutover, Phase 4): the compiled-in plugin
// candies live in their own repos (opencharly/<name>), read at the go.mod-pinned
// version from the Go module graph (go mod download -json) — the same source the build
// compiles, so every valid module version resolves. The plugin-block check and the
// kit/pb shape detection read that module's candy/<name>/charly.yml + Go source (the
// in-repo candy/ dirs are deleted).
//
// DEV-TREE OVERRIDE (opencharly/charly#775): `-dev-plugin <candy-name>=<repo-checkout>`
// (repeatable) builds a COMPILED-IN plugin from a LOCAL checkout instead of its pinned
// module-proxy tag, and emits the workspace that resolves it (go.work.dev, selected by an
// explicit GOWORK — never auto-detected) so a bed run on that binary exercises UNMERGED plugin
// source. Without an override nothing changes: the three committed artifacts stay byte-identical
// and no dev workspace exists.
//
// Reproducible: same `compiled_plugins:` list -> byte-identical outputs (guarded by
// TestPluginsGenReproducible). Run from `scripts/bootstrap-charly.sh`; edit charly.yml's
// compiled_plugins and re-run, never the generated files.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/opencharly/spec/refs"
	"go.yaml.in/yaml/v4"
)

func main() {
	cfg := flag.String("config", "charly/charly.yml", "charly.yml whose compiled_plugins: drives generation (relative to -root)")
	root := flag.String("root", ".", "repo root (contains charly/ and candy/); go.work use-paths are relative to it")
	outGo := flag.String("out", "charly/plugins_generated.go", "generated registration file (relative to -root)")
	outWork := flag.String("gowork", "go.work", "generated go.work (relative to -root)")
	outRefs := flag.String("outrefs", "charly/plugins_refs_generated.go", "generated word->candy-ref index (relative to -root)")
	outDevWork := flag.String("gowork-dev", "go.work.dev", "dev workspace emitted when -dev-plugin is given (relative to -root); removed when it is not, so a stale one can never resolve a local tree for a later build")
	outWelded := flag.String("outwelded", "charly/plugins_welded_refs_generated.go", "generated welded command word->pinned ref index (relative to -root)")
	corpus := flag.String("corpus", "", "optional newline list of plugin repo paths (relative to -root) whose manifests are indexed; the org-wide plugin-* set. Empty => only the compiled_plugins corpus is indexed.")
	var devs devPluginFlag
	flag.Var(&devs, "dev-plugin", "build a compiled-in plugin from a LOCAL checkout instead of its pinned tag: <candy-name>=<repo-checkout> (repeatable). Dev builds only — see the package doc.")
	flag.Parse()

	if err := run(*root, *cfg, *outGo, *outWork, *outDevWork, *outRefs, *outWelded, *corpus, devs); err != nil {
		fmt.Fprintf(os.Stderr, "pluginsgen: %v\n", err)
		os.Exit(1)
	}
}

// devPlugin is one -dev-plugin override: the candy name of a compiled-in plugin, and the local
// checkout of that plugin's repo (the candy module is <dir>/candy/<name>).
type devPlugin struct {
	name string
	dir  string
}

// devPluginFlag collects the repeatable -dev-plugin flags.
type devPluginFlag []devPlugin

func (f *devPluginFlag) String() string {
	specs := make([]string, 0, len(*f))
	for _, d := range *f {
		specs = append(specs, d.name+"="+d.dir)
	}
	return strings.Join(specs, ",")
}

// Set parses ONE <candy-name>=<repo-checkout>. The split is on the FIRST '=' so a checkout path
// may contain one; emptiness and the name's membership in compiled_plugins: are checked by
// resolveDevPlugins, which can name the file that list comes from.
func (f *devPluginFlag) Set(v string) error {
	name, dir, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("want <candy-name>=<repo-checkout>, got %q", v)
	}
	*f = append(*f, devPlugin{name: strings.TrimSpace(name), dir: strings.TrimSpace(dir)})
	return nil
}

func run(root, cfg, outGo, outWork, outDevWork, outRefs, outWelded, corpus string, devs []devPlugin) error {
	genGo, genWork, genDevWork, genRefs, genWelded, err := generate(root, cfg, corpus, devs)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, outGo), genGo, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outGo, err)
	}
	if err := os.WriteFile(filepath.Join(root, outWork), genWork, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outWork, err)
	}
	if err := os.WriteFile(filepath.Join(root, outRefs), genRefs, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outRefs, err)
	}
	if err := os.WriteFile(filepath.Join(root, outWelded), genWelded, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outWelded, err)
	}
	return writeDevWork(root, outDevWork, genDevWork)
}

// writeDevWork materializes the dev workspace — or, when no override is active (genDevWork nil),
// REMOVES it together with the checksum lock a previous dev build wrote beside it.
//
// The removal is the point: go.work.dev is selected by an explicit GOWORK= and never
// auto-detected, so a stale one left behind would keep resolving a local checkout for anyone who
// later built with that GOWORK — a build silently compiling unmerged plugin source while calling
// itself a plain build. The generator owns the file, so the generator deletes it the moment the
// override that justified it is gone.
func writeDevWork(root, rel string, body []byte) error {
	path := filepath.Join(root, rel)
	if body != nil {
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
		return nil
	}
	for _, p := range []string{path, path + ".sum"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale %s: %w", p, err)
		}
	}
	return nil
}

// corpusFetchWorkers bounds how many corpus repos are fetched and indexed at once. Each
// worker spends its time in `git ls-remote` and a cache write, so the bound covers network
// latency, not CPU: sixteen keeps a 109-repo sweep off the critical path without opening an
// unbounded number of git processes beside co-tenant jobs.
const corpusFetchWorkers = 16

// indexedRepo is one repo's contribution to the index: the words it declares, or the error a
// COMPILED plugin's failure must surface as. Fetching and indexing run in parallel; the words
// are merged afterwards in repoList order, so the duplicate-word rules stay deterministic.
type indexedRepo struct {
	repo    string
	refs    map[string]string
	indexed bool
	err     error
}

// collectWordRefs builds the provider-ref INDEX ("<class>:<word>" -> canonical candy ref)
// by reading every plugin repo's OWN `plugin:` block — a pure PROJECTION of the plugin
// repos (boundary-law clause D); core keeps no hand-written word->ref map. An
// unavailable/out-of-tree corpus repo simply contributes no words, while a compiled-in one
// that cannot be indexed is a genuine build error.
//
// A word may be declared by BOTH a compiled-in plugin AND an external one — the by-design
// coexist the runtime per-word loader allows (charly#686): e.g. `kind:kubevirt` is the
// compiled-in plugin-substrate STRUCTURAL kind, re-declared by the external plugin-kubevirt
// alongside its OWN deploy/verb/command words. The compiled-in provider WINS the word; only
// TWO EXTERNAL providers for one word is a hard error (one canonical external provider per
// word).
//
// The second return value names the repos that WERE indexed: the welded index below needs to
// tell "this repo declares no command word" (a config defect, hard error) from "this repo
// could not be fetched" (an unavailable corpus repo, which the contract above tolerates).
func collectWordRefs(names, repoList []string, devRoots map[string]string) (map[string]string, map[string]bool, error) {
	results := make([]indexedRepo, len(repoList))
	sem := make(chan struct{}, corpusFetchWorkers)
	var wg sync.WaitGroup
	for i, repo := range repoList {
		wg.Add(1)
		go func(i int, repo string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = indexOneRepo(repo, names, devRoots)
		}(i, repo)
	}
	wg.Wait()

	wordRefs := map[string]string{}
	indexed := map[string]bool{}
	for i := range results {
		if results[i].err != nil {
			return nil, nil, results[i].err
		}
		if !results[i].indexed {
			continue
		}
		indexed[results[i].repo] = true
		for word, ref := range results[i].refs {
			prev, dup := wordRefs[word]
			if dup && prev != ref {
				_, prevCompiled := repoSetCompiled(names, prev)
				_, thisCompiled := repoSetCompiled(names, ref)
				if prevCompiled == thisCompiled {
					return nil, nil, fmt.Errorf("provider word %s is served by two plugin refs (%s and %s) — a word has one canonical provider", word, prev, ref)
				}
				if thisCompiled {
					// The compiled-in provider owns the word; the external re-declaration
					// coexists (charly#686) and must not error.
					wordRefs[word] = ref
				}
				continue
			}
			wordRefs[word] = ref
		}
	}
	return wordRefs, indexed, nil
}

// indexOneRepo resolves ONE repo to the plugin words it declares. An unavailable external
// repo contributes nothing; a COMPILED plugin that cannot be indexed carries its error back
// for the ordered merge to return.
func indexOneRepo(repo string, names []string, devRoots map[string]string) indexedRepo {
	name, compiled := repoSetCompiled(names, repo)
	// A -dev-plugin override applies to the repo it names whether or not this build COMPILES
	// that plugin in: an out-of-process plugin is served from its own module at run time, and
	// the ref this index publishes is the thing that decides where the host looks. Keying it on
	// `compiled` would restrict the override to plugins this build compiles in.
	//
	// ONE match per repo: a compiled plugin's override is keyed by the name just resolved, so it
	// is a map lookup; only a plugin this build does NOT compile in has to be matched against the
	// override set's own keys.
	repoRoot := devRoots[name]
	if repoRoot == "" && !compiled {
		repoRoot = devRepoRoot(devRoots, repo)
	}
	if repoRoot == "" {
		fetched, ferr := refs.DownloadRepo(repo, "HEAD")
		if ferr != nil {
			if compiled {
				return indexedRepo{err: fmt.Errorf("index plugin %s: %w", repo, ferr)}
			}
			return indexedRepo{}
		}
		repoRoot = fetched
	}
	refsForRepo, err := indexRepoPluginRefs(repoRoot)
	if err != nil {
		if compiled {
			return indexedRepo{err: fmt.Errorf("index plugin %s: %w", repo, err)}
		}
		return indexedRepo{}
	}
	return indexedRepo{repo: repo, refs: refsForRepo, indexed: true}
}

// buildWeldedCommandRefs maps every WELDED command word to the PINNED candy ref that serves
// it ("@github.com/opencharly/<name>/candy/<name>:<tag>").
//
// The welded set itself is scripts/host-command-plugins.txt — the SINGLE SOURCE (R3) the
// release workflow builds and every native package bakes beside the binary. The WORD is read
// from the plugin's OWN manifest (already indexed in wordRefs), never derived from the repo
// name: only the manifest is authoritative about which capability a plugin serves.
//
// A welded plugin that declares no top-level command in the corpus is a hard error. Silently
// emitting nothing would re-create the exact gap this index closes — a welded word with no
// grammar entry and no resolver on a build that has no baked plugins.
func buildWeldedCommandRefs(root string, repoList []string, wordRefs map[string]string, indexedRepos map[string]bool) (map[string]string, error) {
	inCorpus := make(map[string]bool, len(repoList))
	for _, repo := range repoList {
		inCorpus[repo] = true
	}
	path := filepath.Join(root, "scripts", "host-command-plugins.txt")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// A root that carries no welded-plugin set is not the charly packaging tree (a test
		// fixture, a consumer's own charly.yml). It emits NO welded words rather than failing:
		// the emitted index is a projection of a source this root does not have. The real repo
		// always carries the file, and packaging_test.go fails if it is deleted.
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the welded plugin set: %w", err)
	}
	lines := 0
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, tag, ok := strings.Cut(line, "@")
		name, tag = strings.TrimSpace(name), strings.TrimSpace(tag)
		if !ok || name == "" || tag == "" {
			return nil, fmt.Errorf("%s: %q is not <name>@<tag>", path, line)
		}
		lines++
		ref := "github.com/opencharly/" + name + "/candy/" + name
		repo := "github.com/opencharly/" + name
		if !inCorpus[repo] {
			// host-command-plugins.txt names a plugin the plugin corpus does not index: the two
			// single sources disagree, which is a config defect — NOT the tolerated
			// "unavailable corpus repo" case below.
			return nil, fmt.Errorf("welded plugin %s is not in the plugin corpus (charly/plugin_corpus.txt)", name)
		}
		if !indexedRepos[repo] {
			// The repo could not be fetched (offline, or a transient fetch failure). The corpus
			// contract tolerates that — an unavailable out-of-tree repo contributes no words —
			// so the welded word is absent from THIS build rather than failing it. A package
			// install still serves it from the baked binary.
			fmt.Fprintf(os.Stderr, "pluginsgen: welded plugin %s not indexed (unavailable); no derived command word this build\n", name)
			continue
		}
		refWithTag := "@" + ref + ":" + tag
		words := 0
		for identity, wordRef := range wordRefs {
			if wordRef != ref {
				continue
			}
			class, word, parent, ok := splitRefIdentity(identity)
			if !ok || class != "command" || parent != "" {
				continue
			}
			if prev, dup := out[word]; dup && prev != refWithTag {
				return nil, fmt.Errorf("welded command word %q is served by two refs (%s and %s)", word, prev, refWithTag)
			}
			out[word] = refWithTag
			words++
		}
		if words == 0 {
			return nil, fmt.Errorf("welded plugin %s declares no top-level command word in the plugin corpus (is its repo in charly/plugin_corpus.txt?)", name)
		}
	}
	if lines == 0 {
		return nil, fmt.Errorf("%s: the welded plugin set is empty", path)
	}
	return out, nil
}

// splitRefIdentity splits a provider-ref identity "<class>:<word>[:<parent>]" — the
// key grammar pluginProviderRefs is written in. It is the generator's ONE parser of that
// shape (the core has splitCapability; the generator runs without the core).
func splitRefIdentity(identity string) (class, word, parent string, ok bool) {
	parts := strings.Split(identity, ":")
	switch len(parts) {
	case 2:
		return parts[0], parts[1], "", parts[0] != "" && parts[1] != ""
	case 3:
		return parts[0], parts[1], parts[2], parts[0] != "" && parts[1] != ""
	default:
		return "", "", "", false
	}
}

// writeDevOverrideSibling writes (or removes) charly/plugins_dev_generated.go — the UNTRACKED
// sibling that carries the VALUES for devRepoOverrideEntries. It is deliberately not part of the
// tracked wiring: a dev build must leave the tracked tree byte-clean, or the generated-clean guard
// refuses the build whose tracked generated file drifted (and it is right to).
func writeDevOverrideSibling(root string, envPairs []string) error {
	path := filepath.Join(root, "charly", "plugins_dev_generated.go")
	if len(envPairs) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	var b bytes.Buffer
	b.WriteString("// Code generated by charly/internal/pluginsgen. DO NOT EDIT.\n")
	b.WriteString("// UNTRACKED and gitignored: this file exists only in a -dev-plugin build of an OUT-OF-PROCESS\n")
	b.WriteString("// plugin, and carries the CHARLY_REPO_OVERRIDE entries that build was generated with.\n")
	b.WriteString("package main\n\nfunc init() {\n\tdevRepoOverrideEntries = []string{\n")
	for _, pair := range envPairs {
		fmt.Fprintf(&b, "\t\t%q,\n", pair)
	}
	b.WriteString("\t}\n}\n")
	formatted, err := format.Source(b.Bytes())
	if err != nil {
		return fmt.Errorf("format generated dev override sibling: %w\n%s", err, b.String())
	}
	return os.WriteFile(path, formatted, 0o644)
}

// generate produces the byte content of plugins_generated.go + go.work from a
// charly.yml's compiled_plugins: list, WITHOUT writing — so the reproducibility gate
// (TestPluginsGenReproducible) can diff against the committed files.
func generate(root, cfg, corpusFile string, devs []devPlugin) (genGo, genWork, genDevWork, genRefs, genWelded []byte, err error) {
	names, err := readCompiledPlugins(filepath.Join(root, cfg))
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	// devRoots: candy name -> local plugin repo checkout, for the compiled-in plugins a
	// -dev-plugin override re-points. Empty (nil) on a plain build, which then takes every
	// path below exactly as it did before.
	devRoots, err := resolveDevPlugins(devs)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}

	// pluginRepos: the repos whose manifests are indexed — the compiled_plugins: corpus
	// PLUS any org-wide corpus (the umbrella's plugin-* set). Every repo is read for its OWN
	// `plugin:` blocks — the word->ref FACT lives only in each plugin's manifest, never in
	// charly.
	repoList := corpusRepoList(root, corpusFile, names)

	// wordRefs is the generated provider-ref INDEX ("<class>:<word>" -> canonical candy
	// ref), a pure PROJECTION of the plugin repos (boundary-law clause D): the core keeps
	// NO per-kind word->ref map of its own.
	wordRefs, indexedRepos, err := collectWordRefs(names, repoList, devRoots)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}

	// weldedRefs is the WELDED-command index: "word" -> the PINNED candy ref of the plugin
	// every native package bakes beside the binary. The welded set is
	// scripts/host-command-plugins.txt — the ONE source the release workflow builds and the
	// per-distro packages bake (they are NOT in compiled_plugins:). Without this index a
	// dev/worktree build (which has no baked .providers manifest) cannot even PARSE
	// `charly <welded word>`: the word enters no grammar, so it dies as an unknown verb.
	weldedRefs, err := buildWeldedCommandRefs(root, repoList, wordRefs, indexedRepos)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}

	type entry struct {
		name   string // candy dir name under candy/
		module string // go.mod module path (== the importable root package)
		alias  string // import alias in the generated file
		shape  string // "kit" (NewCheckVerb, schema) or "pb" (NewProvider/NewMeta)
	}
	entries := make([]entry, 0, len(names))
	for _, name := range names {
		// The standalone module path is the convention: github.com/opencharly/<name>/candy/<name>.
		// The version comes from the charly module's go.mod require (the pinned Go tag — the
		// sdk/spec contract-module shape) and is required even under a -dev-plugin override: the
		// pin is the release contract, and the override is a dev deviation from it, never a
		// replacement for it (an unpinned compiled plugin is already invalid without one).
		mod := "github.com/opencharly/" + name + "/candy/" + name
		version, err := moduleVersion(filepath.Join(root, "charly", "go.mod"), mod)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("compiled plugin %q: %w", name, err)
		}
		// candyDir is where the plugin's OWN tree is read from: the local checkout a dev
		// override names, else the repo fetched at the pinned tag via the SAME standalone fetch
		// the runtime uses (spec/refs.DownloadRepo). Only the SOURCE of the read differs — the
		// plugin-block check and the kit/pb shape detection below are identical either way.
		candyDir := ""
		if local, ok := devRoots[name]; ok {
			candyDir = filepath.Join(local, "candy", name)
		} else {
			// The module root IS candy/<name>; read it from the Go module graph at the exact
			// version the build compiles (go mod download -json). The graph names EVERY valid
			// module version — a release tag and a commit-pinned pseudo-version alike — because
			// the module proxy is the source the build consumes.
			dir, err := moduleSourceDir(root, mod, version)
			if err != nil {
				return nil, nil, nil, nil, nil, fmt.Errorf("compiled plugin %q: %w", name, err)
			}
			candyDir = dir
		}
		if err := requirePluginBlock(filepath.Join(candyDir, "charly.yml")); err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("compiled plugin %q: %w", name, err)
		}
		shape, err := detectShape(candyDir)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("compiled plugin %q: %w", name, err)
		}
		entries = append(entries, entry{name: name, module: mod, alias: goAlias(name), shape: shape})
	}

	// --- plugins_generated.go ---
	var g bytes.Buffer
	g.WriteString("// Code generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n//\n")
	g.WriteString("// One registerCompiledPlugin() call per plugin candy named in charly.yml\n")
	g.WriteString("// `compiled_plugins:`. Regenerated by `scripts/bootstrap-charly.sh` before `go build`.\n")
	g.WriteString("// Each compiled-in plugin module is a `require` pin in charly/go.mod resolved\n")
	g.WriteString("// from the module proxy (no `use` directive in go.work — see the generator's\n")
	g.WriteString("// go.work writer); a dev build (-dev-plugin) resolves a plugin through go.work.dev\n")
	g.WriteString("// instead. Edit charly.yml's\n")
	g.WriteString("// compiled_plugins and re-run the generator, never this file.\n")
	g.WriteString("package main\n\n")
	if len(entries) > 0 {
		g.WriteString("import (\n")
		for _, e := range entries {
			fmt.Fprintf(&g, "\t%s %q\n", e.alias, e.module)
		}
		g.WriteString(")\n\n")
		g.WriteString("func init() {\n")
		for _, e := range entries {
			// Every compiled-in plugin serves the one method-table service: it exports
			// NewServer() pb.CharlyServer (the same value an out-of-process plugin serves through
			// transport.Main) and CLIMain(args) int for command-mode dispatch in-process.
			fmt.Fprintf(&g, "\tregisterCompiledPlugin(%s.NewServer(), %s.CLIMain)\n", e.alias, e.alias)
		}
		g.WriteString("}\n")
	}
	// --- the OUT-OF-PROCESS dev overrides (opencharly/charly#835) ---
	// A COMPILED-IN plugin's -dev-plugin override rides go.work.dev, which the BUILD reads. An
	// out-of-process plugin is built by the HOST at run time, long after any build-time artefact is
	// out of scope — and the seam that serves it (spec.ProjectLoader.RepoOverrideDir, whose one
	// implementation lives in plugin-loader's own repo) cannot import anything generated here. The
	// env var that seam already parses is the only channel both sides share, so a dev build emits
	// its out-of-process overrides as entries for it; main seeds them, and a user's own
	// CHARLY_REPO_OVERRIDE always wins.
	compiledSet := make(map[string]bool, len(names))
	for _, n := range names {
		compiledSet[n] = true
	}
	var envPairs []string
	for name, dir := range devRoots {
		if !compiledSet[name] {
			envPairs = append(envPairs, "github.com/opencharly/"+name+"="+dir)
		}
	}
	sort.Strings(envPairs)
	// The untracked dev sibling: the VALUES for devRepoOverrideEntries. Written (or removed) here,
	// beside the tracked artefacts, and gitignored, so a dev build leaves the tracked tree
	// byte-clean — which is exactly what the generated-clean guard exists to assert.
	if err := writeDevOverrideSibling(root, envPairs); err != nil {
		return nil, nil, nil, nil, nil, err
	}
	// Declared, and EMPTY, on every build: the tracked artefact must not carry dev state, or the
	// bootstrap's generated-clean guard is right to refuse the build whose tracked generated file
	// drifted. The VALUES ride an untracked, gitignored sibling (written below and by main), so the
	// tracked file is byte-identical in a dev build and a plain one.
	g.WriteString("\n// devRepoOverrideEntries are this build's OUT-OF-PROCESS -dev-plugin overrides, as\n")
	g.WriteString("// CHARLY_REPO_OVERRIDE entries. Assigned by charly/plugins_dev_generated.go, which exists\n")
	g.WriteString("// only in a dev build and is gitignored. See main's seed.\n")
	g.WriteString("var devRepoOverrideEntries []string\n")

	formatted, err := format.Source(g.Bytes())
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("format generated go: %w\n%s", err, g.String())
	}

	// --- plugins_refs_generated.go — the word->candy-ref INDEX. A pure projection of the
	// plugin repos' own `plugin:` blocks (boundary-law clause D): the word->ref FACT lives
	// in each plugin repo, never in charly, and the core keeps no hand-written per-kind
	// map. Regenerated with the rest of the wiring; a new plugin needs its repo in the
	// corpus, no charly code change.
	var r bytes.Buffer
	r.WriteString("// Code generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n//\n")
	r.WriteString("// pluginProviderRefs maps \"<class>:<word>\" -> the canonical candy ref of the plugin\n")
	r.WriteString("// that serves it, DERIVED from every plugin repo's own `plugin:` block (its\n")
	r.WriteString("// `providers:` + `source:`). This is the ONE word->provider fact: it lives in the\n")
	r.WriteString("// plugin repos, never in charly. Regenerate with the rest of the wiring.\n")
	r.WriteString("package main\n\n")
	r.WriteString("var pluginProviderRefs = map[string]string{\n")
	words := make([]string, 0, len(wordRefs))
	for w := range wordRefs {
		words = append(words, w)
	}
	sort.Strings(words)
	for _, w := range words {
		fmt.Fprintf(&r, "\t%q: %q,\n", w, wordRefs[w])
	}
	r.WriteString("}\n")
	formattedRefs, err := format.Source(r.Bytes())
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("format generated refs: %w\n%s", err, r.String())
	}

	// --- plugins_welded_refs_generated.go ---
	// weldedCommandRefs — the WELDED subset of the same word->ref fact, carrying its PIN.
	// The welded plugins are NOT compiled in (they are the ones a native package bakes
	// beside the binary), so on a build with no baked .providers manifest their words had
	// no grammar entry and no resolver. This map is what makes them parseable and
	// buildable-from-source there; the pins come from the welded set's own single source. It is
	// its own file because it derives from TRACKED inputs only, so drift in it is this checkout's
	// own inconsistency, never an upstream move (scripts/check-generated-clean.sh).
	var wr bytes.Buffer
	wr.WriteString("// Code generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n\n")
	wr.WriteString("package main\n\n")
	wr.WriteString("// weldedCommandRefs maps a WELDED top-level command word -> the PINNED candy ref of the\n")
	wr.WriteString("// plugin that serves it. The welded set is scripts/host-command-plugins.txt — the plugins\n")
	wr.WriteString("// every native package bakes beside the binary at /usr/lib/charly/plugins. A package\n")
	wr.WriteString("// install serves these words from those baked binaries; a dev/worktree build has none, so\n")
	wr.WriteString("// the word still enters the CLI grammar and the plugin is host-built from this ref on first\n")
	wr.WriteString("// use. A word a COMPILED-IN provider already serves is listed too — the registered\n")
	wr.WriteString("// provider wins it, so the source fallback is never reached for those.\n")
	wr.WriteString("var weldedCommandRefs = map[string]string{\n")
	weldedWords := make([]string, 0, len(weldedRefs))
	for w := range weldedRefs {
		weldedWords = append(weldedWords, w)
	}
	sort.Strings(weldedWords)
	for _, w := range weldedWords {
		fmt.Fprintf(&wr, "\t%q: %q,\n", w, weldedRefs[w])
	}
	wr.WriteString("}\n")
	formattedWelded, err := format.Source(wr.Bytes())
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("format generated welded refs: %w\n%s", err, wr.String())
	}

	// --- go.work ---
	goVer, err := readGoDirective(filepath.Join(root, "charly", "go.mod"))
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	var w bytes.Buffer
	fmt.Fprintf(&w, "go %s\n\n", goVer)
	w.WriteString("// Generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n")
	w.WriteString("// The charly module plus the compiled-in plugin candies, resolved as PROXY\n")
	w.WriteString("// modules: every compiled-in plugin module\n")
	w.WriteString("// (github.com/opencharly/<name>/candy/<name>) is a `require` pin in\n")
	w.WriteString("// charly/go.mod at its Go tag, resolved from the module proxy — mirroring the\n")
	w.WriteString("// sdk/spec contract modules. There are no workspace members beyond charly;\n")
	w.WriteString("// every plugin module resolves from the proxy, never from an in-repo candy dir.\n")
	w.WriteString("use ./charly\n")

	// --- go.work.dev — the DEV WORKSPACE, emitted ONLY when an override is active ---
	return formatted, w.Bytes(), devWorkspace(goVer, devRoots), formattedRefs, formattedWelded, nil
}

// resolveDevPlugins validates the -dev-plugin overrides against THIS build's compiled_plugins:
// list and returns candy name -> absolute plugin repo checkout, or nil when there are none.
//
// Both checks exist so a mistake fails HERE, naming the flag, instead of surfacing as a
// confusing error out of the `go build`:
//   - the named plugin must BE compiled in, since `compiled_plugins:` is the only set an override
//     can reach — only those modules are linked into the binary at all;
//   - the checkout must BE that plugin's module: the generated registration imports
//     github.com/opencharly/<name>/candy/<name> by the standalone convention, so a checkout whose
//     candy/<name>/go.mod declares any other module path cannot satisfy that import.
func resolveDevPlugins(devs []devPlugin) (map[string]string, error) {
	if len(devs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(devs))
	for _, d := range devs {
		if d.name == "" || d.dir == "" {
			return nil, fmt.Errorf("-dev-plugin %q: want <candy-name>=<repo-checkout>", d.name+"="+d.dir)
		}
		if _, dup := out[d.name]; dup {
			return nil, fmt.Errorf("-dev-plugin %s: given twice", d.name)
		}
		abs, err := filepath.Abs(d.dir)
		if err != nil {
			return nil, fmt.Errorf("-dev-plugin %s: %s: %w", d.name, d.dir, err)
		}
		want := "github.com/opencharly/" + d.name + "/candy/" + d.name
		gomod := filepath.Join(abs, "candy", d.name, "go.mod")
		got, err := readModulePath(gomod)
		if err != nil {
			return nil, fmt.Errorf("-dev-plugin %s: %s: %w (the override must point at that plugin's repo checkout, whose candy/%s declares module %s)", d.name, gomod, err, d.name, want)
		}
		if got != want {
			return nil, fmt.Errorf("-dev-plugin %s: %s declares module %q, want %q — the generated registration imports the plugin by that path", d.name, gomod, got, want)
		}
		out[d.name] = abs
	}
	return out, nil
}

// devWorkspace renders the DEV WORKSPACE (go.work.dev) that a -dev-plugin build resolves with, or
// nil when no override is active.
//
// Why a SECOND workspace file and not a `use` line in go.work (opencharly/charly#775): go.work is
// a TRACKED artifact that every `scripts/bootstrap-charly.sh` regenerates, so a hand-added `use`
// is wiped by the next bootstrap — before the build that wanted it — and a local path could end
// up committed. A differently-named workspace is invisible to `go build`'s auto-detection (which
// looks for exactly `go.work`) and is selected only by an explicit GOWORK=; and Go keys a
// workspace's checksum lock off the WORKSPACE FILE PATH (the workspace sum file is
// <go.work path> + ".sum"), so a dev build's lock lands in go.work.dev.sum and the committed
// go.work stays byte-identical. The committed workspace carries no checksum lock of its own:
// it has ONE member, whose go.sum holds every hash (opencharly/charly#1065).
func devWorkspace(goVer string, devRoots map[string]string) []byte {
	if len(devRoots) == 0 {
		return nil
	}
	names := make([]string, 0, len(devRoots))
	for n := range devRoots {
		names = append(names, n)
	}
	sort.Strings(names)
	var w bytes.Buffer
	fmt.Fprintf(&w, "go %s\n\n", goVer)
	w.WriteString("// Generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n")
	w.WriteString("//\n")
	w.WriteString("// THE DEV WORKSPACE — it exists ONLY because the build was given a -dev-plugin override.\n")
	w.WriteString("// NOT A RELEASE BUILD: each module below resolves from a LOCAL checkout instead of its\n")
	w.WriteString("// pinned module-proxy tag, so a bed run on this binary exercises UNMERGED plugin source.\n")
	w.WriteString("//\n")
	w.WriteString("// The committed workspace is untouched: `go build` auto-detects only a file named exactly\n")
	w.WriteString("// go.work, so this one is used only under an explicit GOWORK=, and a workspace's sum file\n")
	w.WriteString("// is its own path + \".sum\" (go.work.dev.sum — the dev build's OWN lock; the committed\n")
	w.WriteString("// workspace has none, because it has ONE member whose go.sum carries every hash). A plain\n")
	w.WriteString("// build never reads this file, and scripts/bootstrap-charly.sh DELETES it (with its lock)\n")
	w.WriteString("// the first time it runs without an override.\n")
	w.WriteString("//\n")
	w.WriteString("// Overridden:\n")
	for _, n := range names {
		fmt.Fprintf(&w, "//   %s -> %s\n", n, filepath.Join(devRoots[n], "candy", n))
	}
	w.WriteString("use ./charly\n")
	for _, n := range names {
		fmt.Fprintf(&w, "use %s\n", workUsePath(filepath.Join(devRoots[n], "candy", n)))
	}
	return w.Bytes()
}

// workUsePath renders a workspace `use` path as a single token. A path that needs quoting MUST be
// quoted or the workspace file is simply a syntax error, and a dev override is an ARBITRARY local
// path — a checkout under a directory whose name contains a space is an ordinary path, not an
// exotic one. The rule is Go's own (cmd/vendor/golang.org/x/mod/modfile MustQuote, applied by
// AutoQuote — what `go work use` writes); it is spelled out here because pluginsgen deliberately
// imports nothing beyond the stdlib + yaml + spec/refs, and pulling golang.org/x/mod into charly's
// module graph for one predicate would cost more than it explains.
func workUsePath(p string) string {
	for _, r := range p {
		switch r {
		case ' ', '"', '\'', '`':
			return strconv.Quote(p)
		case '(', ')', '[', ']', '{', '}', ',':
			if len(p) > 1 {
				return strconv.Quote(p)
			}
		default:
			if !unicode.IsPrint(r) {
				return strconv.Quote(p)
			}
		}
	}
	if p == "" || strings.Contains(p, "//") || strings.Contains(p, "/*") {
		return strconv.Quote(p)
	}
	return p
}

// readCompiledPlugins reads ONLY the compiled_plugins: list from a charly.yml,
// tolerating every other key (it decodes into a one-field struct).
func readCompiledPlugins(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var doc struct {
		CompiledPlugins []string `yaml:"compiled_plugins"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return doc.CompiledPlugins, nil
}

// corpusRepoList returns the plugin repos whose manifests the word->ref index covers: the
// compiled_plugins: list PLUS the org-wide corpus file, so an out-of-tree plugin (a substrate
// served out-of-process, never compiled in) is still discoverable by word. Sorted, so the
// generated index is stable. This is the ONE place that set is built — the generator and the
// index soundness gate (internal/pluginsgen/main_test.go, TestPluginsRefsIndexSound) must not
// disagree about what "the corpus" means.
func corpusRepoList(root, corpusFile string, names []string) []string {
	repoSet := map[string]bool{}
	for _, n := range names {
		repoSet["github.com/opencharly/"+n] = true
	}
	for _, r := range readCorpus(root, corpusFile) {
		if r != "" {
			repoSet[strings.TrimSpace(r)] = true
		}
	}
	repoList := make([]string, 0, len(repoSet))
	for r := range repoSet {
		repoList = append(repoList, r)
	}
	sort.Strings(repoList)
	return repoList
}

// readCorpus returns the plugin repo paths named in the optional corpus file (the
// umbrella's org-wide plugin-* set, one repo path per line). Empty/absent => nil: only
// the compiled_plugins corpus is indexed.
func readCorpus(root, path string) []string {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// repoSetCompiled reports whether a repo path (or a candy/provider REF under it) is one of
// the compiled-in plugin repos (github.com/opencharly/<name>) — a compiled repo that cannot
// be indexed is fatal.
// devRepoRoot returns the local checkout a -dev-plugin override points this repo at, whether or not
// this build compiles that plugin in. Keyed by candy name, and a repo is
// github.com/opencharly/<name> (or a subpath of it) — the same predicate repoSetCompiled uses, shared
// rather than re-derived so the two cannot drift (R3).
func devRepoRoot(devRoots map[string]string, repo string) string {
	for name, dir := range devRoots {
		if pluginRepoMatches(repo, name) {
			return dir
		}
	}
	return ""
}

// pluginRepoMatches reports whether repo IS the plugin repo named name — the repository root
// github.com/opencharly/<name>, or a path under it (a candy/provider REF is "<root>/candy/<x>", a
// repo PATH is exactly <root>). ONE predicate: two spellings of it is how a dev override silently
// stops matching the repo it names (opencharly/charly#835).
func pluginRepoMatches(repo, name string) bool {
	root := "github.com/opencharly/" + name
	return repo == root || strings.HasPrefix(repo, root+"/")
}

func repoSetCompiled(names []string, repo string) (string, bool) {
	for _, n := range names {
		// root OR a subpath: a candy/provider REF is "<root>/candy/<x>", while a repo
		// PATH is exactly <root> — one predicate serves both (R3).
		if pluginRepoMatches(repo, n) {
			return n, true
		}
	}
	return "", false
}

// indexRepoPluginRefs returns the word->candy-ref map from a plugin repo CHECKOUT's OWN
// candy/*/charly.yml `plugin:` blocks (providers: + source:). The checkout is the repo fetched at
// its default branch — read without a pinned version, since the corpus is a set of repos and the
// ref recorded is the plugin's own declared `source:` (path-only, tagless), which the runtime
// resolver re-fetches at the charly-go.mod-pinned tag — or, under a -dev-plugin override, the
// LOCAL checkout, so both callers read a tree the same way.
func indexRepoPluginRefs(root string) (map[string]string, error) {
	out := map[string]string{}
	candyRoot := filepath.Join(root, "candy")
	entries, err := os.ReadDir(candyRoot)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		yml := filepath.Join(candyRoot, e.Name(), "charly.yml")
		b, err := os.ReadFile(yml)
		if err != nil {
			continue
		}
		// Tolerant decode: a candy charly.yml's top level is a MIX of entity mappings
		// (the candy, sibling skill/hook entities) AND scalars (`version:`). Decode into
		// yaml.Node and only read the mapping entries that carry candy.plugin.
		var doc map[string]yaml.Node
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", yml, err)
		}
		for _, node := range doc {
			if node.Kind != yaml.MappingNode {
				continue
			}
			var ent struct {
				Candy struct {
					Plugin struct {
						Providers []string `yaml:"providers"`
						Source    string   `yaml:"source"`
					} `yaml:"plugin"`
				} `yaml:"candy"`
			}
			if err := node.Decode(&ent); err != nil {
				continue
			}
			src := strings.TrimSpace(ent.Candy.Plugin.Source)
			if src == "" || src == "builtin" {
				continue
			}
			for _, w := range ent.Candy.Plugin.Providers {
				w = strings.TrimSpace(w)
				if w == "" {
					continue
				}
				out[w] = src
			}
		}
	}
	return out, nil
}

// pluginModulePath returns a compiled plugin candy's module path: the candy's
// `plugin.source:` field when it names a module path (the candy de-submodule
// cutover's standalone shape — e.g. github.com/opencharly/plugin-port/candy/plugin-port),
// falling back to candy/<name>/go.mod when source is absent or `builtin` (the
// in-repo state). source: is the module path of record for compiled-in plugins;
// the go.mod fallback keeps `source: builtin` candies (plugin-agentteams,
// plugin-dsh) resolving against their in-repo module.
func pluginModulePath(candyDir, name string) (string, error) {
	src, err := readPluginSource(filepath.Join(candyDir, "charly.yml"), name)
	if err != nil {
		return "", err
	}
	if src != "" {
		return src, nil
	}
	return readModulePath(filepath.Join(candyDir, "go.mod"))
}

// readPluginSource returns the module path from a compiled plugin candy's
// `plugin.source:` field, or "" when the field is absent or `builtin` (the two
// forms meaning "no standalone module path — fall back to candy/<name>/go.mod").
// The top-level charly.yml key is the candy name; sibling entities (e.g. a
// `<name>-cli-skill` block) carry other top-level keys and no candy.plugin.source,
// so the lookup is by the candy name itself.
func readPluginSource(path, name string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read candy charly.yml: %w", err)
	}
	var doc map[string]struct {
		Candy struct {
			Plugin struct {
				Source string `yaml:"source"`
			} `yaml:"plugin"`
		} `yaml:"candy"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return "", fmt.Errorf("parse candy charly.yml %s: %w", path, err)
	}
	e, ok := doc[name]
	if !ok {
		return "", nil
	}
	src := strings.TrimSpace(e.Candy.Plugin.Source)
	if src == "builtin" {
		return "", nil
	}
	return src, nil
}

// moduleSourceDir returns a module's SOURCE directory as the Go toolchain resolves it, for the
// exact version the build uses. `go mod download -json` accepts every valid module version — a
// release tag and a commit-pinned pseudo-version alike — where a git-ref fetch cannot: a
// pseudo-version names a commit, not a ref. It also DOWNLOADS the module source, so the returned
// Dir is present on a COLD cache too; `go list -m -json` reports the version but leaves Dir empty
// until something else downloads the source, which is why a release build in CI must use this.
// The Dir is the module root (candy/<name>), the same source the build compiles, so the generator
// reads what the binary will actually contain.
func moduleSourceDir(root, module, version string) (string, error) {
	cmd := exec.Command("go", "mod", "download", "-json", module+"@"+version)
	cmd.Dir = filepath.Join(root, "charly")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go mod download %s@%s: %w: %s", module, version, err, strings.TrimSpace(stderr.String()))
	}
	var m struct {
		Dir   string
		Error string
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return "", fmt.Errorf("decoding go mod download %s@%s: %w", module, version, err)
	}
	if strings.TrimSpace(m.Error) != "" {
		return "", fmt.Errorf("go mod download %s@%s: %s", module, version, m.Error)
	}
	if strings.TrimSpace(m.Dir) == "" {
		return "", fmt.Errorf("go mod download %s@%s: no source directory", module, version)
	}
	return m.Dir, nil
}

// moduleVersion returns the pinned version for a module path from a go.mod's require list —
// the Go-tag version (v0.2026j.hhmm form) the compiled-in plugin modules are pinned at.
func moduleVersion(gomodPath, module string) (string, error) {
	f, err := os.Open(gomodPath)
	if err != nil {
		return "", fmt.Errorf("open go.mod: %w", err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, module+" "); ok {
			ver := strings.TrimSpace(rest)
			if ver == "" {
				return "", fmt.Errorf("empty version for %s in %s", module, gomodPath)
			}
			return ver, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no require pin for %s in %s (a compiled plugin must be pinned in charly/go.mod)", module, gomodPath)
}

// readModulePath returns the `module` path declared in a go.mod.
func readModulePath(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open go.mod: %w (a compiled plugin must be its own Go module)", err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, "module "); ok {
			return strings.TrimSpace(rest), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no module directive in go.mod")
}

// readGoDirective returns the `go` version directive from a go.mod (for go.work's go line).
func readGoDirective(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, "go "); ok {
			return strings.TrimSpace(rest), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no go directive in %s", path)
}

// requirePluginBlock asserts a candy's charly.yml declares a plugin: block — guarding
// against listing a non-plugin candy in compiled_plugins (which would compile in a
// package with no NewProvider/NewMeta). A coarse textual check is sufficient here;
// `charly box validate` does the authoritative plugin-candy validation.
func requirePluginBlock(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read candy charly.yml: %w", err)
	}
	if !bytes.Contains(b, []byte("plugin:")) {
		return fmt.Errorf("candy has no plugin: block — only plugin candies may be compiled in")
	}
	return nil
}

// detectShape guards that a compiled-in plugin exports the method-table constructors from a
// textual scan of its Go at codegen time (never runtime; avoids importing the candy module,
// keeping pluginsgen stdlib+yaml only): NewServer() pb.CharlyServer and CLIMain(args []string) int.
// A compiled_plugins entry that lacks either is not on the released transport and is refused here
// with the missing name.
func detectShape(candyDir string) (string, error) {
	var hasServer, hasCLI bool
	err := filepath.WalkDir(candyDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if bytes.Contains(b, []byte("func NewServer(")) {
			hasServer = true
		}
		if bytes.Contains(b, []byte("func CLIMain(")) {
			hasCLI = true
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if !hasServer {
		return "", fmt.Errorf("plugin exports no NewServer() pb.CharlyServer — it is not on the released method-table service")
	}
	if !hasCLI {
		return "", fmt.Errorf("plugin exports no CLIMain(args []string) int — every compiled-in plugin carries its command-mode entry")
	}
	return "server", nil
}

// goAlias turns a candy dir name into a stable, valid Go import alias (cp_<sanitized>).
func goAlias(name string) string {
	var b strings.Builder
	b.WriteString("cp_")
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}
