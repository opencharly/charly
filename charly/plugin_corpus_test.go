package main

import (
	"os"
	"strings"
	"testing"
)

// TestPluginCorpusIsSorted: the list is read as a set, so its order carries no meaning. Sorted, each addition has
// one place.
func TestPluginCorpusIsSorted(t *testing.T) {
	b, err := os.ReadFile("plugin_corpus.txt")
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
