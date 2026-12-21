package main

// plugin_override_precedence_test.go — the override-precedence contract of the plugin-binary
// resolver (D-REF-9): a CHARLY_REPO_OVERRIDE tree for a plugin's repository outranks a baked provider
// binary. Core asks spec/proc's one parse of the variable, keyed by the plugin's repository
// (pluginRepoPath, from the candy's source ref); a malformed entry or a missing tree fails the plugin
// load and never serves other bytes.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
)

// TestPluginRepoPath_NamesTheRepoOfAPluginSource: an override is matched by the plugin's repo, so
// the derivation from the candy's source: declaration must yield exactly the key an override
// entry matches (spec.ParseRemoteRef — the same parse the remote-image resolve path uses). A
// source that names no remote repo (a ./-relative or absolute path, a bare single-segment name)
// yields "": nothing for an override to match.
//
// The short form (`owner/repo`, with or without a candy sub-path) names github.com/owner/repo, as the
// left side of an override entry does, so the two sides agree. `candy/plugin-local`
// (a two-segment RELATIVE dir) normalizes the same way, which is consistent: a user writing
// that exact LHS into CHARLY_REPO_OVERRIDE gets the same `github.com/candy/plugin-local` key, so
// the two sides agree instead of diverging.
func TestPluginRepoPath_NamesTheRepoOfAPluginSource(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"github.com/opencharly/plugin-h4/candy/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"@github.com/opencharly/plugin-h4/candy/plugin-h4:v2026.237.1417", "github.com/opencharly/plugin-h4"},
		{"opencharly/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"@opencharly/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"opencharly/plugin-h4/candy/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"opencharly/plugin-h4/candy/plugin-h4:v2026.237.1417", "github.com/opencharly/plugin-h4"},
		{"candy/plugin-local", "github.com/candy/plugin-local"},
		{"./candy/plugin-local", ""},
		{"../candy/plugin-local", ""},
		{"/abs/candy/plugin-local", ""},
		{"plugin-local", ""},
		{"", ""},
	} {
		if got := pluginRepoPath(tc.source); got != tc.want {
			t.Errorf("pluginRepoPath(%q) = %q, want %q", tc.source, got, tc.want)
		}
	}
}

// TestResolvePluginBinary_OverrideOutranksBakedBinary is the wave's core claim: when an
// override names the plugin's repo, the BAKED binary MUST NOT serve — the bytes come from
// the override tree — and both the bypass and the served tree are named on stderr.
func TestResolvePluginBinary_OverrideOutranksBakedBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("the override arm host-builds a real module")
	}
	bakedDir := t.TempDir()
	bakedBin := filepath.Join(bakedDir, "plugin-h4")
	if err := os.WriteFile(bakedBin, []byte("prebuilt"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, bakedDir, "plugin-h4", "verb:h4")
	isolatePluginSearch(t, bakedDir)
	cache := os.Getenv("CHARLY_CACHE_DIR")

	root := t.TempDir()
	srcDir := writeMinimalPluginModule(t, root, "plugin-h4")
	const repo = "github.com/opencharly/plugin-h4"
	t.Setenv(proc.RepoOverrideEnv, repo+"="+root)

	var bin, overrideRoot string
	var err error
	stderr := captureStderr(t, func() {
		bin, overrideRoot, err = resolvePluginBinary(context.Background(), srcDir, "plugin-h4", repo)
	})
	if err != nil {
		t.Fatalf("the override arm must build from the overridden source: %v", err)
	}
	if overrideRoot != root {
		t.Fatalf("resolvePluginBinary override root = %q, want %q", overrideRoot, root)
	}
	if bin == bakedBin {
		t.Fatalf("the BAKED binary %s served an overridden repo — the override must outrank it", bakedBin)
	}
	if wantDir := filepath.Join(cache, "plugin-build", "views"); filepath.Dir(bin) != wantDir {
		t.Fatalf("the override arm must host-build into the store's view dir %s; got %s", wantDir, bin)
	}
	if !strings.Contains(stderr, "ignoring baked binary "+bakedBin) || !strings.Contains(stderr, "CHARLY_REPO_OVERRIDE root "+root+" is authoritative") {
		t.Fatalf("the bypassed baked binary must be named LOUDLY; stderr:\n%s", stderr)
	}
	line := captureStderr(t, func() { reportPluginServed("plugin-h4", srcDir, bin, overrideRoot) })
	want := "plugin plugin-h4: using LOCAL OVERRIDE " + root + " — serving " + bin
	if !strings.Contains(line, want) {
		t.Fatalf("provenance line %q is missing %q", line, want)
	}
	if !strings.Contains(line, "source "+srcDir) {
		t.Fatalf("the override line must name the tree the build ran from; stderr:\n%s", line)
	}
}

// TestResolvePluginBinary_NoOverrideLeavesTheBakedPathIntact is the control: an override of another
// repository leaves this one's baked binary serving.
func TestResolvePluginBinary_NoOverrideLeavesTheBakedPathIntact(t *testing.T) {
	bakedDir := t.TempDir()
	bakedBin := filepath.Join(bakedDir, "plugin-h4")
	if err := os.WriteFile(bakedBin, []byte("prebuilt"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, bakedDir, "plugin-h4", "verb:h4")
	isolatePluginSearch(t, bakedDir)

	const repo = "github.com/opencharly/plugin-h4"
	t.Setenv(proc.RepoOverrideEnv, "github.com/opencharly/other="+t.TempDir())

	bin, overrideRoot, err := resolvePluginBinary(context.Background(), t.TempDir(), "plugin-h4", repo)
	if err != nil || bin != bakedBin || overrideRoot != "" {
		t.Fatalf("with no override the baked binary must serve unchanged; got (%q,%q,%v), want (%q,\"\",nil)", bin, overrideRoot, err, bakedBin)
	}
	line := captureStderr(t, func() { reportPluginServed("plugin-h4", "", bin, overrideRoot) })
	if !strings.Contains(line, "served from baked binary "+bakedBin) {
		t.Fatalf("the no-override line must stay the baked line; stderr:\n%s", line)
	}
}

// TestResolvePluginBinary_MalformedOverrideFailsLoud: a malformed entry is an error the resolver
// returns, with a baked binary at hand that it does not fall back to.
func TestResolvePluginBinary_MalformedOverrideFailsLoud(t *testing.T) {
	bakedDir := t.TempDir()
	bakedBin := filepath.Join(bakedDir, "plugin-h4")
	if err := os.WriteFile(bakedBin, []byte("prebuilt"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, bakedDir, "plugin-h4", "verb:h4")
	isolatePluginSearch(t, bakedDir)

	t.Setenv(proc.RepoOverrideEnv, "broken")

	bin, overrideRoot, err := resolvePluginBinary(context.Background(), t.TempDir(), "plugin-h4", "github.com/opencharly/plugin-h4")
	if err == nil || !strings.Contains(err.Error(), `malformed entry "broken"`) {
		t.Fatalf("the malformed override must fail the resolution; got (%q,%q,%v)", bin, overrideRoot, err)
	}
	if bin != "" || overrideRoot != "" {
		t.Fatalf("a failed override question must not resolve a binary; got (%q,%q)", bin, overrideRoot)
	}
}

// TestResolvePluginBinary_ShortFormServesTheOverrideTree: an entry written `owner/repo` names the
// github.com repository, a repository with no entry is not overridden, and a missing tree is an error.
func TestResolvePluginBinary_ShortFormServesTheOverrideTree(t *testing.T) {
	if testing.Short() {
		t.Skip("the override arm host-builds a real module")
	}
	isolatePluginSearch(t, "")
	cache := os.Getenv("CHARLY_CACHE_DIR")

	root := t.TempDir()
	srcDir := writeMinimalPluginModule(t, root, "plugin-h4")
	t.Setenv(proc.RepoOverrideEnv, "opencharly/plugin-h4="+root)

	bin, overrideRoot, err := resolvePluginBinary(context.Background(), srcDir, "plugin-h4", "github.com/opencharly/plugin-h4")
	if err != nil {
		t.Fatalf("the short-form entry must resolve: %v", err)
	}
	if overrideRoot != root {
		t.Fatalf("override root = %q, want %q (the short-form entry must normalize)", overrideRoot, root)
	}
	if wantDir := filepath.Join(cache, "plugin-build", "views"); filepath.Dir(bin) != wantDir {
		t.Fatalf("the overridden source must be host-built into the store's view dir %s; got %s", wantDir, bin)
	}
	if root2, ok, err := repoOverrideRootFor("github.com/opencharly/other"); err != nil || ok {
		t.Fatalf("a repo with NO entry must not be reported as overridden; got (%q,%v,%v)", root2, ok, err)
	}
	t.Setenv(proc.RepoOverrideEnv, "opencharly/plugin-h4=/nonexistent-override-tree-charly-h4")
	if _, _, err := resolvePluginBinary(context.Background(), srcDir, "plugin-h4", "github.com/opencharly/plugin-h4"); err == nil {
		t.Fatal("a missing override target must fail loud, not fall back to the baked/source path")
	}
}

// TestRepoOverrideRootFor_RepolessSourceMatchesNoOverride: a plugin whose source names no remote
// repository is untouched by the setting, a malformed one included.
func TestRepoOverrideRootFor_RepolessSourceMatchesNoOverride(t *testing.T) {
	t.Setenv(proc.RepoOverrideEnv, "broken")
	if root, ok, err := repoOverrideRootFor(""); root != "" || ok || err != nil {
		t.Fatalf("repoOverrideRootFor(\"\") = (%q,%v,%v), want no override", root, ok, err)
	}
}

// writeCommandPluginProject writes a MINIMAL real project whose candy declares command:<word> with
// the given source: ref — the declaration resolveCommandPluginBinary scans for the plugin's repo,
// and (the candy dir being a buildable Go module) the source the override arm builds.
func writeCommandPluginProject(t *testing.T, root, name, word, source string) string {
	t.Helper()
	srcDir := writeMinimalPluginModule(t, root, name)
	candyYAML := name + ":\n    description: a command-plugin fixture candy.\n    plugin:\n        providers:\n            - subcommand:" + word + "\n        source: " + source + "\n    step:\n        - check: command=true\n          id: " + name + "-check\n          command: \"true\"\n"
	if err := os.WriteFile(filepath.Join(srcDir, "charly.yml"), []byte(candyYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	rootYAML := "discover:\n    - path: candy\n      recursive: true\n"
	if err := os.WriteFile(filepath.Join(root, "charly.yml"), []byte(rootYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	return srcDir
}

// TestResolveCommandPluginBinary_OverrideOutranksTheBakedManifest: on the command path an override
// of the plugin's repository outranks the baked binary the .providers manifest names for the word. The
// manifest records class:word and no repository, so the project scan names it. The override entry is
// the short form (owner/repo) of the candy's own source: declaration, so the match proves both sides
// normalize to github.com/owner/repo.
func TestResolveCommandPluginBinary_OverrideOutranksTheBakedManifest(t *testing.T) {
	if testing.Short() {
		t.Skip("the override arm host-builds a real module")
	}
	const word = "zzoverridecmd"
	const candyName = "plugin-zzoverridecmd"
	bakedDir := t.TempDir()
	isolatePluginSearch(t, bakedDir)
	// The store root is <CHARLY_CACHE_DIR>/plugin-build, and isolatePluginSearch owns that root
	// (it is the ONE cache override — storekit.CacheDir). Read it BACK from the environment after
	// isolation rather than minting a second temp dir before it: a capture taken before
	// isolatePluginSearch names a directory the build never writes to, so the assertion below would
	// fail on a correct run.
	cache := os.Getenv("CHARLY_CACHE_DIR")
	bakedBin := filepath.Join(bakedDir, candyName)
	if err := os.WriteFile(bakedBin, []byte("prebuilt"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, bakedDir, candyName, "subcommand:"+word)
	discoverBakedPluginWords() // the REAL .providers → class:word wiring main runs at startup
	defer delete(bakedPluginBinaries, provKey(ClassCommand, word))
	if got := bakedPluginBinaries[provKey(ClassCommand, word)]; got != bakedBin {
		t.Fatalf("the baked manifest hit = %q, want %q", got, bakedBin)
	}

	project := t.TempDir()
	writeCommandPluginProject(t, project, candyName, word, "opencharly/"+candyName)
	t.Chdir(project)

	// The entry is the short form of the candy's own source: ref, so it matches only when the
	// derivation normalized that to github.com/opencharly/<candy>.
	root := t.TempDir()
	t.Setenv(proc.RepoOverrideEnv, "opencharly/"+candyName+"="+root)

	var bin string
	var err error
	stderr := captureStderr(t, func() { bin, err = resolveCommandPluginBinary(context.Background(), word) })
	if err != nil {
		t.Fatalf("resolveCommandPluginBinary with an override for the plugin's repo: %v", err)
	}
	if bin == bakedBin {
		t.Fatalf("the BAKED manifest hit %s served an overridden repo — the override must outrank it", bakedBin)
	}
	if wantDir := filepath.Join(cache, "plugin-build", "views"); filepath.Dir(bin) != wantDir {
		t.Fatalf("the override arm must host-build into the store's view dir %s; got %s", wantDir, bin)
	}
	if !strings.Contains(stderr, "ignoring baked binary "+bakedBin) {
		t.Fatalf("the bypassed baked binary must be named LOUDLY; stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "using LOCAL OVERRIDE "+root) {
		t.Fatalf("the command path must log the override provenance (the exec'd plugin IS the process); stderr:\n%s", stderr)
	}

	// Control: with no override the baked manifest hit serves, with the candy declared in the project,
	// so the scan ran.
	t.Setenv(proc.RepoOverrideEnv, "")
	bin2, err2 := resolveCommandPluginBinary(context.Background(), word)
	if err2 != nil || bin2 != bakedBin {
		t.Fatalf("with no override the baked shortcut must serve unchanged; got (%q,%v), want %q", bin2, err2, bakedBin)
	}
}

// TestResolveCommandPluginBinary_BakedServesWithNoProjectHit is the control for a deployed
// container: `.providers` maps the word to a baked binary and the working directory is no project, so
// no repository is derivable and the baked binary serves.
func TestResolveCommandPluginBinary_BakedServesWithNoProjectHit(t *testing.T) {
	const word = "zzbakednoproj"
	bakedDir := t.TempDir()
	isolatePluginSearch(t, bakedDir)
	bakedBin := filepath.Join(bakedDir, "plugin-zzbakednoproj")
	if err := os.WriteFile(bakedBin, []byte("prebuilt"), 0o755); err != nil {
		t.Fatal(err)
	}
	bakedPluginBinaries[provKey(ClassCommand, word)] = bakedBin
	defer delete(bakedPluginBinaries, provKey(ClassCommand, word))

	t.Chdir(t.TempDir())

	bin, err := resolveCommandPluginBinary(context.Background(), word)
	if err != nil || bin != bakedBin {
		t.Fatalf("a project-less baked command must serve unchanged; got (%q,%v), want %q", bin, err, bakedBin)
	}
}
