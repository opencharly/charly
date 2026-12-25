package main

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// The generation the tests below share: it downloads the repository of each built-in plugin.
var (
	generatedOnce    sync.Once
	generatedGo      []byte
	generatedErr     error
	generatedBuiltin map[string]string // the files of the built-in plugins, by path
)

// generatedWiring is plugins_generated.go for this repository. The error is kept and reported by each test,
// because a t.Fatal inside the once would end the first test and leave the others without a cause.
func generatedWiring(t *testing.T) []byte {
	t.Helper()
	generatedOnce.Do(func() {
		root := filepath.Join("..", "..", "..")
		var names []string
		if names, generatedErr = readCompiledPlugins(filepath.Join(root, "charly", "charly.yml")); generatedErr != nil {
			return
		}
		dir := t.TempDir()
		var builtin map[string]string
		if builtin, generatedErr = writeBuiltins(root, dir, names); generatedErr != nil {
			return
		}
		generatedBuiltin = treeOf(t, dir)
		generatedGo, generatedErr = generate(names, builtin)
	})
	if generatedErr != nil {
		t.Fatalf("generate: %v", generatedErr)
	}
	return generatedGo
}

// TestPluginsGenReproducible fails when the committed plugins_generated.go is not what `compiled_plugins:` and
// the pins of go.mod give.
func TestPluginsGenReproducible(t *testing.T) {
	generated := generatedWiring(t)
	committed, err := os.ReadFile(filepath.Join("..", "..", "plugins_generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(committed) != string(generated) {
		t.Errorf("charly/plugins_generated.go is stale: run scripts/bootstrap-charly.sh and commit it.\n--- committed ---\n%s\n--- generated ---\n%s", committed, generated)
	}
}

// TestCarriedFilesAreGenerated compares the committed files of the built-in plugins with what their
// repositories hold at the revs the binary is built from.
func TestCarriedFilesAreGenerated(t *testing.T) {
	generatedWiring(t)
	want, got := generatedBuiltin, treeOf(t, filepath.Join("..", "..", "builtin"))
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

// TestTheFilesOfAPluginReplaceThoseBefore: the directory holds what the plugins of the call bring and nothing of an
// earlier one, others may read it, and nothing is left beside it.
func TestTheFilesOfAPluginReplaceThoseBefore(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	names, err := readCompiledPlugins(filepath.Join(root, "charly", "charly.yml"))
	if err != nil || len(names) == 0 {
		t.Fatalf("the built-in plugins: %v, %v", names, err)
	}
	copied := t.TempDir()
	dir := filepath.Join(copied, "charly", "builtin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stale"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceBuiltins(root, dir, names[:1]); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("the directory: %v, %v", info, err)
	}
	if got := treeOf(t, dir); len(got) == 0 || got["stale"] != "" || got[filepath.Join(names[0], "charly.yml")] == "" {
		t.Errorf("%d files", len(got))
	} else if _, stale := got["stale"]; stale {
		t.Error("a file of the replaced directory is left")
	}
	if beside, err := os.ReadDir(filepath.Dir(dir)); err != nil || len(beside) != 1 {
		t.Errorf("beside the directory: %v, %v", beside, err)
	}
}

// TestAnUnreadablePluginLeavesTheFilesAlone: the files stay as they were, and nothing is left beside them.
func TestAnUnreadablePluginLeavesTheFilesAlone(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "charly", "builtin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{filepath.Join(dir, "kept"): "here", filepath.Join(root, "charly", "go.mod"): "module m\n"} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := replaceBuiltins(root, dir, []string{"plugin-none"}); err == nil {
		t.Fatal("a plugin that go.mod does not require was written")
	}
	want := map[string]string{"go.mod": "module m\n", filepath.Join("builtin", "kept"): "here"}
	if got := treeOf(t, filepath.Join(root, "charly")); !maps.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	if _, err := replaceBuiltins(root, dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a core without plugins keeps their directory: %v", err)
	}
}

// TestADirectoryThatCannotBeReplacedStays: the files of before are the ones the repository holds.
func TestADirectoryThatCannotBeReplacedStays(t *testing.T) {
	in := t.TempDir()
	dir := filepath.Join(in, "builtin")
	if err := errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(filepath.Join(dir, "kept"), nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	if err := replaceDir(dir, filepath.Join(in, "missing"), filepath.Join(in, "old")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%v", err)
	}
	if _, kept := treeOf(t, dir)["kept"]; !kept {
		t.Error("the directory is gone")
	}
}
