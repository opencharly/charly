package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginCorpusIsSorted holds the corpus convention: the hand-maintained repo list is read as
// a SET (corpusRepoList sorts it), so its order carries no meaning — keeping it sorted makes every
// addition's placement deterministic and a duplicate visible. The file's header states the same
// rule; this test is what keeps it true.
func TestPluginCorpusIsSorted(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "plugin_corpus.txt"))
	if err != nil {
		t.Fatalf("read the corpus: %v", err)
	}
	var repos []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		repos = append(repos, line)
	}
	if len(repos) == 0 {
		t.Fatal("the corpus lists no repository")
	}
	for i := 1; i < len(repos); i++ {
		if repos[i-1] > repos[i] {
			t.Fatalf("plugin_corpus.txt is not sorted: %q precedes %q (entry %d)", repos[i-1], repos[i], i)
		}
	}
}
