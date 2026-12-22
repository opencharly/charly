// Command pluginsgen writes what builds the plugins of a charly.yml's `compiled_plugins:` into the binary:
// charly/plugins_generated.go, which registers each; charly/builtin, the documents and schemas the binary
// carries of each; and the repo-root go.work.
//
// A plugin is read at the version charly/go.mod requires. pluginsgen imports no plugin module, so
// scripts/bootstrap-charly.sh runs it before the `go build` that needs its output, with GOWORK=off so that a
// stale go.work cannot stop it.
//
// `-dev-plugin <plugin>=<repo-checkout>` (repeatable) builds a plugin from a local checkout. A built-in
// one resolves through go.work.dev, which only an explicit GOWORK selects; every other one through a
// CHARLY_REPO_OVERRIDE entry. No tracked file changes by it.
//
// The same list gives the same bytes (TestPluginsGenReproducible).
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"
)

func main() {
	cfg := flag.String("config", "charly/charly.yml", "charly.yml whose compiled_plugins: drives generation (relative to -root)")
	root := flag.String("root", ".", "repo root (contains charly/); go.work use-paths are relative to it")
	outGo := flag.String("out", "charly/plugins_generated.go", "generated registration file (relative to -root)")
	outWork := flag.String("gowork", "go.work", "generated go.work (relative to -root)")
	outDevWork := flag.String("gowork-dev", "go.work.dev", "dev workspace emitted when -dev-plugin is given (relative to -root); removed when it is not, so a stale one can never resolve a local tree for a later build")
	var devs devPluginFlag
	flag.Var(&devs, "dev-plugin", "build a built-in plugin from a LOCAL checkout instead of its pinned tag: <plugin>=<repo-checkout> (repeatable). Dev builds only — see the package doc.")
	flag.Parse()

	if err := run(*root, *cfg, *outGo, *outWork, *outDevWork, devs); err != nil {
		fmt.Fprintf(os.Stderr, "pluginsgen: %v\n", err)
		os.Exit(1)
	}
}

// repositoryOf is the repository of a plugin, whose Go module stands at its root (D-PLUG-1).
func repositoryOf(name string) string { return "github.com/opencharly/" + name }

// devPlugin is one -dev-plugin override: a plugin, and the local checkout of its repository.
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

// Set parses ONE <plugin>=<repo-checkout>. The split is on the FIRST '=' so a checkout path
// may contain one; emptiness and the name's membership in compiled_plugins: are checked by
// resolveDevPlugins, which can name the file that list comes from.
func (f *devPluginFlag) Set(v string) error {
	name, dir, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("want <plugin>=<repo-checkout>, got %q", v)
	}
	*f = append(*f, devPlugin{name: strings.TrimSpace(name), dir: strings.TrimSpace(dir)})
	return nil
}

func run(root, cfg, outGo, outWork, outDevWork string, devs []devPlugin) error {
	names, err := readCompiledPlugins(filepath.Join(root, cfg))
	if err != nil {
		return err
	}
	builtin, err := writeBuiltins(root, filepath.Join(root, builtinDir), names)
	if err != nil {
		return err
	}
	genGo, genWork, genDevWork, err := generate(root, cfg, devs, builtin)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, outGo), genGo, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outGo, err)
	}
	if err := os.WriteFile(filepath.Join(root, outWork), genWork, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outWork, err)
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

// carriedFiles is written with the first plugin: go:embed refuses a directory without files, and core has none
// when it carries no plugin.
const carriedFiles = `
// builtinFiles holds the files of every built-in plugin.
//
//go:embed all:builtin
var builtinFiles embed.FS

// builtinTree returns the files the binary carries of the built-in plugin name.
func builtinTree(name string) fs.FS {
	tree, err := fs.Sub(builtinFiles, "builtin/"+name)
	if err != nil {
		panic("built-in plugin " + name + ": " + err.Error())
	}
	return tree
}
`

// generate produces the byte content of plugins_generated.go + go.work from a
// charly.yml's compiled_plugins: list, WITHOUT writing — so the reproducibility gate
// (TestPluginsGenReproducible) can diff against the committed files.
func generate(root, cfg string, devs []devPlugin, builtin map[string]string) (genGo, genWork, genDevWork []byte, err error) {
	names, err := readCompiledPlugins(filepath.Join(root, cfg))
	if err != nil {
		return nil, nil, nil, err
	}
	// devRoots: candy name -> local plugin repo checkout, for the built-in plugins a
	// -dev-plugin override re-points. Empty (nil) on a plain build, which then takes every
	// path below exactly as it did before.
	devRoots, err := resolveDevPlugins(devs)
	if err != nil {
		return nil, nil, nil, err
	}

	type entry struct {
		name   string
		module string // go.mod module path (== the importable root package)
		alias  string // import alias in the generated file
	}
	entries := make([]entry, 0, len(names))
	for _, name := range names {
		// The version comes from the charly module's go.mod require (the pinned Go tag — the
		// sdk/spec contract-module shape) and is required even under a -dev-plugin override: the
		// pin is the release contract, and the override is a dev deviation from it, never a
		// replacement for it (an unpinned compiled plugin is already invalid without one).
		mod := repositoryOf(name)
		if _, err := moduleVersion(filepath.Join(root, "charly", "go.mod"), mod); err != nil {
			return nil, nil, nil, fmt.Errorf("compiled plugin %q: %w", name, err)
		}
		entries = append(entries, entry{name: name, module: mod, alias: goAlias(name)})
	}

	// --- plugins_generated.go ---
	var g bytes.Buffer
	g.WriteString("// Code generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n//\n")
	g.WriteString("// One registerCompiledPlugin() call per plugin named in charly.yml\n")
	g.WriteString("// `compiled_plugins:`. Regenerated by `scripts/bootstrap-charly.sh` before `go build`.\n")
	g.WriteString("// Each built-in plugin module is a `require` pin in charly/go.mod resolved\n")
	g.WriteString("// from the module proxy (no `use` directive in go.work — see the generator's\n")
	g.WriteString("// go.work writer); a dev build (-dev-plugin) resolves a plugin through go.work.dev\n")
	g.WriteString("// instead. Edit charly.yml's\n")
	g.WriteString("// compiled_plugins and re-run the generator, never this file.\n")
	g.WriteString("package main\n\n")
	if len(entries) > 0 {
		g.WriteString("import (\n\t\"embed\"\n\t\"io/fs\"\n\n")
		for _, e := range entries {
			fmt.Fprintf(&g, "\t%s %q\n", e.alias, e.module)
		}
		g.WriteString(")\n\n")
		g.WriteString("func init() {\n")
		for _, e := range entries {
			// Every built-in plugin serves the one method-table service: it exports
			// NewServer() pb.CharlyServer (the same value an out-of-process plugin serves through
			// transport.Main) and CLIMain(args) int for command-mode dispatch in-process.
			// The entry names the repository, rev and tag the server is built from (D-CORE-4).
			fmt.Fprintf(&g, "\tregisterCompiledPlugin(%s, %s.NewServer(), %s.CLIMain)\n", builtin[e.name], e.alias, e.alias)
		}
		g.WriteString("}\n" + carriedFiles)
	}
	// --- the OUT-OF-PROCESS dev overrides ---
	// A COMPILED-IN plugin's -dev-plugin override rides go.work.dev, which the BUILD reads. An
	// out-of-process plugin is built by the HOST at run time, long after any build-time artefact is
	// out of scope. CHARLY_REPO_OVERRIDE is the one way to run a repository from a working tree
	// (D-REF-9), so a dev build emits
	// its out-of-process overrides as entries for it; main seeds them, and a user's own
	// CHARLY_REPO_OVERRIDE always wins.
	compiledSet := make(map[string]bool, len(names))
	for _, n := range names {
		compiledSet[n] = true
	}
	var envPairs []string
	for name, dir := range devRoots {
		if !compiledSet[name] {
			envPairs = append(envPairs, repositoryOf(name)+"="+dir)
		}
	}
	sort.Strings(envPairs)
	// The untracked dev sibling: the VALUES for devRepoOverrideEntries. Written (or removed) here,
	// beside the tracked artefacts, and gitignored, so a dev build leaves the tracked tree
	// byte-clean — which is exactly what the generated-clean guard exists to assert.
	if err := writeDevOverrideSibling(root, envPairs); err != nil {
		return nil, nil, nil, err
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
		return nil, nil, nil, fmt.Errorf("format generated go: %w\n%s", err, g.String())
	}

	// --- go.work ---
	goVer, err := readGoDirective(filepath.Join(root, "charly", "go.mod"))
	if err != nil {
		return nil, nil, nil, err
	}
	var w bytes.Buffer
	fmt.Fprintf(&w, "go %s\n\n", goVer)
	w.WriteString("// Generated by charly/internal/pluginsgen (run by scripts/bootstrap-charly.sh). DO NOT EDIT.\n")
	w.WriteString("// The charly module is the one member. A built-in plugin is a `require` of\n")
	w.WriteString("// charly/go.mod, resolved from the module proxy.\n")
	w.WriteString("use ./charly\n")

	// --- go.work.dev — the DEV WORKSPACE, emitted ONLY when an override is active ---
	return formatted, w.Bytes(), devWorkspace(goVer, devRoots), nil
}

// resolveDevPlugins returns the absolute checkout of each plugin a -dev-plugin override names, or nil when
// there are none. A checkout that is not that plugin's module is refused here, where the message can name the
// flag: the generated registration imports the plugin by its module path.
func resolveDevPlugins(devs []devPlugin) (map[string]string, error) {
	if len(devs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(devs))
	for _, d := range devs {
		if d.name == "" || d.dir == "" {
			return nil, fmt.Errorf("-dev-plugin %q: want <plugin>=<repo-checkout>", d.name+"="+d.dir)
		}
		if _, dup := out[d.name]; dup {
			return nil, fmt.Errorf("-dev-plugin %s: given twice", d.name)
		}
		abs, err := filepath.Abs(d.dir)
		if err != nil {
			return nil, fmt.Errorf("-dev-plugin %s: %s: %w", d.name, d.dir, err)
		}
		want := repositoryOf(d.name)
		gomod := filepath.Join(abs, "go.mod")
		got, err := readModulePath(gomod)
		if err != nil {
			return nil, fmt.Errorf("-dev-plugin %s: %s: %w (the override must point at the checkout of module %s)", d.name, gomod, err, want)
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
// Why a SECOND workspace file and not a `use` line in go.work: go.work is
// a TRACKED artifact that every `scripts/bootstrap-charly.sh` regenerates, so a hand-added `use`
// is wiped by the next bootstrap — before the build that wanted it — and a local path could end
// up committed. A differently-named workspace is invisible to `go build`'s auto-detection (which
// looks for exactly `go.work`) and is selected only by an explicit GOWORK=; and Go keys a
// workspace's checksum lock off the WORKSPACE FILE PATH (the workspace sum file is
// <go.work path> + ".sum"), so a dev build's lock lands in go.work.dev.sum and the committed
// go.work stays byte-identical. The committed workspace carries no checksum lock of its own:
// it has ONE member, whose go.sum holds every hash.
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
		fmt.Fprintf(&w, "//   %s -> %s\n", n, devRoots[n])
	}
	w.WriteString("use ./charly\n")
	for _, n := range names {
		fmt.Fprintf(&w, "use %s\n", workUsePath(devRoots[n]))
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

// goModule is what the Go toolchain says of a downloaded module version: its source directory and
// the commit the version names.
type goModule struct {
	Dir    string
	Error  string
	Origin struct{ Hash string }
}

// downloadModule downloads a module version and returns what the toolchain says of it.
func downloadModule(root, module, version string) (goModule, error) {
	var m goModule
	cmd := exec.Command("go", "mod", "download", "-json", module+"@"+version)
	cmd.Dir = filepath.Join(root, "charly")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return m, fmt.Errorf("go mod download %s@%s: %w: %s", module, version, err, strings.TrimSpace(stderr.String()))
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return m, fmt.Errorf("decoding go mod download %s@%s: %w", module, version, err)
	}
	if strings.TrimSpace(m.Error) != "" {
		return m, fmt.Errorf("go mod download %s@%s: %s", module, version, m.Error)
	}
	if strings.TrimSpace(m.Dir) == "" {
		return m, fmt.Errorf("go mod download %s@%s: no source directory", module, version)
	}
	return m, nil
}

// moduleVersion returns the pinned version for a module path from a go.mod's require list —
// the Go-tag version (v0.2026j.hhmm form) the built-in plugin modules are pinned at.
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
