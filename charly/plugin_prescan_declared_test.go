package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestPrescanReadsDeclaredPluginsAtTheirRelease — a `plugin:` entry's words are registered from
// the release it declares, for the root manifest and for a flat import's; an entry without a
// release is not fetched.
func TestPrescanReadsDeclaredPluginsAtTheirRelease(t *testing.T) {
	const word = "prescandeclaredverb"
	repo := t.TempDir()
	candyDir := filepath.Join(repo, "candy", "plugin-declared")
	if err := os.MkdirAll(candyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `plugin-declared:
    candy:
        description: a prescan test plugin candy declaring a scalar-sugar primary.
        plugin:
            source: github.com/opencharly/plugin-declared/candy/plugin-declared
            providers:
                - verb:` + word + `
            primary:
                ` + word + `: method
`
	if err := os.WriteFile(filepath.Join(candyDir, "charly.yml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	orig, args := resolveRemotePluginRepo, os.Args
	t.Cleanup(func() { resolveRemotePluginRepo, os.Args = orig, args })
	os.Args = []string{"charly", "check"}
	var fetched []string
	resolveRemotePluginRepo = func(ref, _ string) (string, error) {
		fetched = append(fetched, ref)
		return repo, nil
	}

	project := t.TempDir()
	sibling := `plugin:
    plugin-declared: {repo: opencharly/plugin-declared, release: v2026.001.0000, digest: "sha256:0"}
    plugin-unpinned: {repo: opencharly/plugin-unpinned}
`
	if err := os.WriteFile(filepath.Join(project, "plugins.yml"), []byte(sibling), 0o644); err != nil {
		t.Fatal(err)
	}
	root := []byte(`import:
    - plugins.yml
plugin:
    plugin-declared: {repo: opencharly/plugin-declared, release: v2026.002.0000, digest: "sha256:0"}
`)
	prescanDeclaredPluginWords(root, project)

	want := []string{"github.com/opencharly/plugin-declared:v2026.001.0000", "github.com/opencharly/plugin-declared:v2026.002.0000"}
	slices.Sort(fetched)
	if !slices.Equal(fetched, want) {
		t.Fatalf("fetched %v, want %v", fetched, want)
	}
	if _, ok := pluginPrimaries[word]; !ok {
		t.Fatalf("the declared plugin's word %q was not registered", word)
	}
}
