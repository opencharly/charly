package main

import (
	"os"
	"path/filepath"
	"regexp"

	"strings"
	"testing"
)

// TestNoHardcodedYAMLFilenames is the file-agnostic invariant guard. charly.yml
// is the ONE YAML filename the code knows. The binary-embedded default config is
// node-form YAML (//go:embed charly.yml, embed_defaults.go), parsed by the
// same unified loader as any project charly.yml. Outside migration code (which must name legacy
// files to migrate FROM) and tests, no source may hardcode a per-kind project
// filename — discovery + the UnifiedFileName constant cover them all. build.yml
// and sidecar.yml are now legacy filenames (named only in migration + tests);
// deploy.yml (per-machine host state) and charly.yml are deliberately NOT in the
// forbidden set.
func TestNoHardcodedYAMLFilenames(t *testing.T) {
	forbidden := regexp.MustCompile(`"(box|candy|base|vm|pod|kubernetes|check|local|image|images|layer)\.yml"`)
	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range entries {
		if strings.HasSuffix(f, "_test.go") || strings.HasPrefix(f, "migrate_") {
			continue // tests + migration are the sanctioned homes for legacy names
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if m := forbidden.FindString(line); m != "" {
				t.Errorf("%s:%d hardcodes per-kind filename %s — use discovery / UnifiedFileName:\n  %s",
					f, i+1, m, strings.TrimSpace(line))
			}
		}
	}
}
