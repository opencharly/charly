package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestWorkspaceHasOneMemberAndNoSumFile pins the committed workspace's shape, and it owns
// the fact opencharly/charly#1065 filed: the workspace has exactly ONE member, so its build
// list IS that member's build list, and every hash that build needs is already in
// charly/go.sum — the workspace has no checksum lock of its own.
//
// go.work.sum was that lock, and it was a FOSSIL: a lock nobody prunes rots silently, and
// 134 of its 180 lines named a version no lock in this repo carries. It is deleted, and
// this gate keeps it gone — the file must not sit beside go.work, tracked or not, because a
// tracked one is a lock that lies about what the build needs, and an untracked one is the
// same rot with a shorter fuse. The workspace's checksum story lives in the member's
// go.sum, where `go mod tidy` writes it and the module lock can prune it.
//
// The measurement behind the deletion: with a FRESH module cache (401 MB downloaded from
// the proxy), `go list -test -deps ./...` over the member resolved every package and
// wrote no workspace sum — the member's go.sum carried every hash.
func TestWorkspaceHasOneMemberAndNoSumFile(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	work, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		t.Fatalf("read go.work: %v", err)
	}
	var members []string
	for _, line := range strings.Split(string(work), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "use" {
			members = append(members, fields[1])
		}
	}
	if len(members) != 1 {
		t.Fatalf("go.work has %d member(s) (%v), want exactly 1 — the workspace's checksum lock is empty only while the workspace IS one member's build list, and a second member is how the go.work.sum fossil came back (opencharly/charly#1065)", len(members), members)
	}
	if want := "./charly"; members[0] != want {
		t.Errorf("go.work's member is %q, want %q", members[0], want)
	}
	sum := filepath.Join(root, "go.work.sum")
	if _, err := os.Stat(sum); err == nil {
		t.Errorf("%s sits beside go.work — the single member's go.sum carries every hash the build needs, so the workspace has no checksum lock of its own (opencharly/charly#1065). Delete it.", sum)
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", sum, err)
	}
}

// TestPluginModulePath_SourceDriven verifies the module path of record is the
// candy's `plugin.source:` field when it names a module path (the cutover's
// standalone shape), not the candy's go.mod.
func TestPluginModulePath_SourceDriven(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"charly.yml": "my-plugin:\n    candy:\n        plugin:\n            source: github.com/opencharly/plugin-port/candy/plugin-port\n",
		"go.mod":     "module github.com/opencharly/charly/candy/plugin-port\n\ngo 1.26.4\n",
	})
	mod, err := pluginModulePath(dir, "my-plugin")
	if err != nil {
		t.Fatalf("pluginModulePath: %v", err)
	}
	if want := "github.com/opencharly/plugin-port/candy/plugin-port"; mod != want {
		t.Fatalf("source-driven module path: got %q want %q", mod, want)
	}
}

// TestPluginModulePath_BuiltinFallback pins the `source: builtin` fallback: the
// module path comes from candy/<name>/go.mod when source is builtin (the in-repo
// state for plugin-agentteams / plugin-dsh).
func TestPluginModulePath_BuiltinFallback(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"charly.yml": "my-plugin:\n\n    candy:\n        plugin:\n            source: builtin\n",
		"go.mod":     "module github.com/opencharly/charly/candy/my-plugin\n\ngo 1.26.4\n",
	})
	mod, err := pluginModulePath(dir, "my-plugin")
	if err != nil {
		t.Fatalf("pluginModulePath: %v", err)
	}
	if want := "github.com/opencharly/charly/candy/my-plugin"; mod != want {
		t.Fatalf("builtin fallback: got %q want %q", mod, want)
	}
}

// TestPluginModulePath_SiblingSkillEntityNoSource pins that a candy file with a
// sibling `<name>-cli-skill` entity (no plugin.source on the candy itself) still
// resolves the module from go.mod — the multi-top-key shape plugin-dsh,
// plugin-agentteams and plugin-ollama carry.
func TestPluginModulePath_SiblingSkillEntityNoSource(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"charly.yml": "my-plugin:\n\n    candy:\n        plugin:\n            providers:\n                - command:dsh\nmy-plugin-cli-skill:\n    skill:\n        name: my-plugin-cli-skill\n",
		"go.mod":     "module github.com/opencharly/charly/candy/my-plugin\n\ngo 1.26.4\n",
	})
	mod, err := pluginModulePath(dir, "my-plugin")
	if err != nil {
		t.Fatalf("pluginModulePath: %v", err)
	}
	if want := "github.com/opencharly/charly/candy/my-plugin"; mod != want {
		t.Fatalf("no-source fallback: got %q want %q", mod, want)
	}
}

// TestDevPluginOverrideReadsTheLocalTree is the regression test for opencharly/charly#775: a
// -dev-plugin override must build a compiled-in plugin FROM THE LOCAL CHECKOUT — the module the
// dev workspace `use`s, the word->ref index, and the plugin-block/shape reads, all off that tree.
//
// It is hermetic, and that is what makes it a proof rather than a claim: the temp root holds no
// other copy of the plugin and the corpus is empty, so a word that exists ONLY in the local
// candy's charly.yml can appear in the generated index only if the generator read the local tree.
// (Before the override there was no local read at all: every read went to the module-proxy tag.)
func TestDevPluginOverrideReadsTheLocalTree(t *testing.T) {
	root := t.TempDir()
	writeCandy(t, root, map[string]string{
		"charly/go.mod": "module github.com/opencharly/charly\n\ngo 1.26.4\n\n" +
			"require (\n\tgithub.com/opencharly/plugin-fake/candy/plugin-fake v0.2026001.1200\n)\n",
		"charly/charly.yml": "compiled_plugins:\n    - plugin-fake\n",
	})
	local := filepath.Join(root, "local", "plugin-fake")
	writeCandy(t, local, map[string]string{
		"candy/plugin-fake/go.mod":     "module github.com/opencharly/plugin-fake/candy/plugin-fake\n\ngo 1.26.4\n",
		"candy/plugin-fake/main.go":    "package main\n\nfunc NewServer() any { return nil }\n\nfunc CLIMain(args []string) int { return 0 }\n",
		"candy/plugin-fake/charly.yml": "plugin-fake:\n    candy:\n        plugin:\n            providers:\n                - check:local-only-word\n            source: github.com/opencharly/plugin-fake/candy/plugin-fake\n",
	})

	genGo, genWork, genDevWork, genRefs, _, err := generate(root, "charly/charly.yml", "", []devPlugin{{name: "plugin-fake", dir: local}})
	if err != nil {
		t.Fatalf("generate with a dev override: %v", err)
	}
	if want := "github.com/opencharly/plugin-fake/candy/plugin-fake"; !strings.Contains(string(genGo), want) {
		t.Fatalf("plugins_generated.go does not import %s:\n%s", want, genGo)
	}
	if want := `"check:local-only-word"`; !strings.Contains(string(genRefs), want) {
		t.Fatalf("the word->ref index does not carry %s — the index did not read the LOCAL tree:\n%s", want, genRefs)
	}
	// The committed workspace stays override-free: the build resolves the local module through
	// the DEV workspace only, so a plain build cannot inherit the override.
	if strings.Contains(string(genWork), "plugin-fake") {
		t.Fatalf("go.work names the dev override — the committed workspace must stay override-free:\n%s", genWork)
	}
	wantUse := "use " + filepath.Join(local, "candy", "plugin-fake")
	if !strings.Contains(string(genDevWork), wantUse) {
		t.Fatalf("go.work.dev does not carry %q:\n%s", wantUse, genDevWork)
	}
	if !strings.Contains(string(genDevWork), "use ./charly") {
		t.Fatalf("go.work.dev does not keep the charly module (the build runs from charly/):\n%s", genDevWork)
	}
}

// TestDevWorkspaceAbsentWithoutAnOverride pins the other half of the guarantee: a build with no
// override produces NO dev workspace, so nothing new appears in the tree and nothing can resolve
// a local checkout by accident.
func TestDevWorkspaceAbsentWithoutAnOverride(t *testing.T) {
	if got := devWorkspace("1.26.4", nil); got != nil {
		t.Fatalf("devWorkspace with no override = %q, want nil", got)
	}
}

// TestDevWorkspaceQuotesAPathThatNeedsIt pins the one place the generated workspace could become a
// syntax error instead of a build error: a `use` path is a single whitespace-delimited token, and a
// dev override is an ARBITRARY local path — one under a directory with a space is ordinary, not
// exotic. Go's own writer quotes such a path (modfile.AutoQuote, which `go work use` writes with);
// this asserts the generator follows that rule, and only when it is needed.
func TestDevWorkspaceQuotesAPathThatNeedsIt(t *testing.T) {
	withSpace := filepath.Join(t.TempDir(), "a checkout")
	got := string(devWorkspace("1.26.4", map[string]string{"plugin-fake": withSpace}))
	want := "use " + strconv.Quote(filepath.Join(withSpace, "candy", "plugin-fake")) + "\n"
	if !strings.Contains(got, want) {
		t.Fatalf("go.work.dev does not carry %q:\n%s", want, got)
	}

	plain := filepath.Join(t.TempDir(), "checkout")
	got = string(devWorkspace("1.26.4", map[string]string{"plugin-fake": plain}))
	want = "use " + filepath.Join(plain, "candy", "plugin-fake") + "\n"
	if !strings.Contains(got, want) {
		t.Fatalf("go.work.dev did not carry the unquoted %q:\n%s", want, got)
	}
}

// TestResolveDevPluginsAcceptsAPluginThisBuildDoesNotCompileIn: the flag is the ONE dev-loop bridge,
// and an OUT-OF-PROCESS plugin is not in compiled_plugins: — it is served from its own module at run
// time, and the ref this generator publishes decides where the host looks. Refusing it here was
// charly#835: every deploy-substrate plugin's change was unprovable against its own unmerged head.
// The checkout must still BE that plugin's module, which the sibling test below pins.
func TestResolveDevPluginsAcceptsAPluginThisBuildDoesNotCompileIn(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"candy/plugin-other/go.mod": "module github.com/opencharly/plugin-other/candy/plugin-other\n\ngo 1.26.4\n",
	})
	got, err := resolveDevPlugins([]devPlugin{{name: "plugin-other", dir: dir}})
	if err != nil {
		t.Fatalf("resolveDevPlugins refused a plugin this build does not COMPILE IN: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	if got["plugin-other"] != abs {
		t.Fatalf("resolveDevPlugins = %v, want plugin-other -> %s", got, abs)
	}
}

// TestDevRepoRootMatchesACheckoutWhicheverPlacement: the ref-index projection must apply a
// -dev-plugin override for the repo it names regardless of placement, or the out-of-process case
// stays unreachable and the flag is class-specific again.
func TestDevRepoRootMatchesACheckoutWhicheverPlacement(t *testing.T) {
	devs := map[string]string{"plugin-other": "/checkout"}
	for _, repo := range []string{
		"github.com/opencharly/plugin-other",
		"github.com/opencharly/plugin-other/candy/plugin-other",
	} {
		if got := devRepoRoot(devs, repo); got != "/checkout" {
			t.Errorf("devRepoRoot(%q) = %q, want /checkout", repo, got)
		}
	}
	if got := devRepoRoot(devs, "github.com/opencharly/plugin-fake"); got != "" {
		t.Errorf("devRepoRoot matched an unrelated repo: %q", got)
	}
}

// TestResolveDevPluginsRejectsACheckoutThatIsNotThatPlugin pins the second check: the generated
// registration imports github.com/opencharly/<name>/candy/<name>, so a checkout whose candy
// declares any other module path cannot satisfy that import. Failing here names the flag, the
// go.mod and both paths — instead of leaving a go build to fail with none of them.
func TestResolveDevPluginsRejectsACheckoutThatIsNotThatPlugin(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"candy/plugin-fake/go.mod": "module github.com/opencharly/plugin-other/candy/plugin-fake\n\ngo 1.26.4\n",
	})
	_, err := resolveDevPlugins([]devPlugin{{name: "plugin-fake", dir: dir}})
	if err == nil {
		t.Fatal("resolveDevPlugins accepted a checkout whose module path is not the compiled-in plugin's")
	}
	if !strings.Contains(err.Error(), "plugin-other") {
		t.Fatalf("resolveDevPlugins err = %v, want it to name the module path it actually found", err)
	}
}

func writeCandy(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
