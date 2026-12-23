package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// generatedWiring caches one pluginsgen run for the gates below: it downloads each built-in plugin's
// repository, and a second run would tell nothing more.
var (
	generatedOnce    sync.Once
	generatedGo      []byte
	generatedWork    []byte
	generatedDevWork []byte
	generatedErr     error
	// generatedBuiltinDir holds the generated files of the built-in plugins.
	generatedBuiltinDir string
)

// generatedPluginWiring returns the generated wiring for the repository's own tree. The
// error is stored by the once and reported by the caller, never by the once body: a t.Fatal
// inside sync.Once would blame whichever gate happened to run first and skip the other.
func generatedPluginWiring(t *testing.T) (genGo, genWork []byte) {
	t.Helper()
	generatedOnce.Do(func() {
		root := filepath.Join("..", "..", "..") // charly/internal/pluginsgen -> repo root
		cfg := filepath.Join("charly", "charly.yml")
		names, err := readCompiledPlugins(filepath.Join(root, cfg))
		if err != nil {
			generatedErr = err
			return
		}
		if generatedBuiltinDir, generatedErr = os.MkdirTemp("", "builtin"); generatedErr != nil {
			return
		}
		builtin, err := writeBuiltins(root, generatedBuiltinDir, names)
		if err != nil {
			generatedErr = err
			return
		}
		generatedGo, generatedWork, generatedDevWork, generatedErr = generate(root, cfg, nil, builtin)
	})
	if generatedErr != nil {
		t.Fatalf("generate: %v", generatedErr)
	}
	// A plain generation must emit NO dev workspace: the tree gains nothing, and a later build
	// cannot pick one up by accident (writeDevWork deletes any stale one on this path).
	if generatedDevWork != nil {
		t.Errorf("a plain generation produced a dev workspace (%d bytes) — it must exist only for a -dev-plugin build", len(generatedDevWork))
	}
	return generatedGo, generatedWork
}

// TestPluginsGenReproducible fails when a committed generated file is not what the tracked inputs give:
// plugins_generated.go comes from `compiled_plugins:` and the go.mod pins, go.work from the go directive.
func TestPluginsGenReproducible(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	genGo, genWork := generatedPluginWiring(t)
	for _, tc := range []struct {
		rel string
		got []byte
	}{
		{filepath.Join("charly", "plugins_generated.go"), genGo},
		{"go.work", genWork},
	} {
		committed, err := os.ReadFile(filepath.Join(root, tc.rel))
		if err != nil {
			t.Fatalf("read committed %s: %v", tc.rel, err)
		}
		if string(committed) != string(tc.got) {
			t.Errorf("%s is stale — re-run `scripts/bootstrap-charly.sh` (pluginsgen) and commit it.\n--- committed ---\n%s\n--- regenerated ---\n%s",
				tc.rel, committed, tc.got)
		}
	}
}

// TestWorkspaceHasOneMemberAndNoSumFile: the workspace has one member, whose go.sum holds every hash the build
// needs. A go.work.sum beside it is a second lock nobody prunes, tracked or not.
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
		t.Fatalf("go.work has %d member(s) (%v), want exactly 1 — the workspace's checksum lock is empty only while the workspace IS one member's build list, and a second member is how the go.work.sum fossil came back", len(members), members)
	}
	if want := "./charly"; members[0] != want {
		t.Errorf("go.work's member is %q, want %q", members[0], want)
	}
	sum := filepath.Join(root, "go.work.sum")
	if _, err := os.Stat(sum); err == nil {
		t.Errorf("%s sits beside go.work — the single member's go.sum carries every hash the build needs, so the workspace has no checksum lock of its own. Delete it.", sum)
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", sum, err)
	}
}

// TestDevPluginOverrideReadsTheLocalTree: a -dev-plugin override builds a built-in plugin from the local
// checkout, through the dev workspace alone.
func TestDevPluginOverrideReadsTheLocalTree(t *testing.T) {
	root := t.TempDir()
	writeCandy(t, root, map[string]string{
		"charly/go.mod": "module github.com/opencharly/charly\n\ngo 1.26.4\n\n" +
			"require (\n\tgithub.com/opencharly/plugin-fake v0.2026001.1200\n)\n",
		"charly/charly.yml": "compiled_plugins:\n    - plugin-fake\n",
	})
	local := filepath.Join(root, "local", "plugin-fake")
	writeCandy(t, local, map[string]string{
		"go.mod":    "module github.com/opencharly/plugin-fake\n\ngo 1.26.4\n",
		"plugin.go": "package fake\n\nfunc NewServer() any { return nil }\n",
	})

	genGo, genWork, genDevWork, err := generate(root, "charly/charly.yml", []devPlugin{{name: "plugin-fake", dir: local}}, map[string]string{"plugin-fake": "builtinPlugin{}"})
	if err != nil {
		t.Fatalf("generate with a dev override: %v", err)
	}
	for _, want := range []string{"github.com/opencharly/plugin-fake", "registerCompiledPlugin(builtinPlugin{}, cp_plugin_fake.NewServer())\n"} {
		if !strings.Contains(string(genGo), want) {
			t.Fatalf("plugins_generated.go does not have %s:\n%s", want, genGo)
		}
	}
	// The committed workspace stays override-free: the build resolves the local module through
	// the DEV workspace only, so a plain build cannot inherit the override.
	if strings.Contains(string(genWork), "plugin-fake") {
		t.Fatalf("go.work names the dev override — the committed workspace must stay override-free:\n%s", genWork)
	}
	wantUse := "use " + local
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
	want := "use " + strconv.Quote(withSpace) + "\n"
	if !strings.Contains(got, want) {
		t.Fatalf("go.work.dev does not carry %q:\n%s", want, got)
	}

	plain := filepath.Join(t.TempDir(), "checkout")
	got = string(devWorkspace("1.26.4", map[string]string{"plugin-fake": plain}))
	want = "use " + plain + "\n"
	if !strings.Contains(got, want) {
		t.Fatalf("go.work.dev did not carry the unquoted %q:\n%s", want, got)
	}
}

// TestResolveDevPluginsAcceptsAPluginThisBuildDoesNotCompileIn: -dev-plugin takes a plugin that runs beside the
// binary too, which the host then builds from the given checkout.
func TestResolveDevPluginsAcceptsAPluginThisBuildDoesNotCompileIn(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"go.mod": "module github.com/opencharly/plugin-other\n\ngo 1.26.4\n",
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

// TestResolveDevPluginsRejectsACheckoutThatIsNotThatPlugin pins the second check: the generated
// registration imports github.com/opencharly/<name>, so a checkout that declares any other
// module path cannot satisfy that import. Failing here names the flag, the
// go.mod and both paths — instead of leaving a go build to fail with none of them.
func TestResolveDevPluginsRejectsACheckoutThatIsNotThatPlugin(t *testing.T) {
	dir := t.TempDir()
	writeCandy(t, dir, map[string]string{
		"go.mod": "module github.com/opencharly/plugin-other\n\ngo 1.26.4\n",
	})
	_, err := resolveDevPlugins([]devPlugin{{name: "plugin-fake", dir: dir}})
	if err == nil {
		t.Fatal("resolveDevPlugins accepted a checkout whose module path is not the built-in plugin's")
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

// TestCarriedFilesAreGenerated compares the committed files of the built-in plugins with what their
// repositories hold at the revs the binary is built from.
func TestCarriedFilesAreGenerated(t *testing.T) {
	generatedPluginWiring(t)
	want, got := treeOf(t, generatedBuiltinDir), treeOf(t, filepath.Join("..", "..", "builtin"))
	for name, data := range want {
		if got[name] != data {
			t.Errorf("charly/builtin/%s differs from its repository; run scripts/bootstrap-charly.sh", name)
		}
		delete(got, name)
	}
	for name := range got {
		t.Errorf("charly/builtin/%s belongs to no built-in plugin", name)
	}
}

// treeOf is every file below dir by its path. Without a built-in plugin there is no dir.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return files
	}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		files[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
