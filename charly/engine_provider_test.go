package main

import (
	"testing"

	"github.com/opencharly/spec/container"
)

// TestEngineProviderClassServesEveryDeclaredOp proves the contract's engine driver table answers
// describe for the compiled-in engine words and that hostEngineBinary resolves podman's binary.
func TestEngineProviderClassServesEveryDeclaredOp(t *testing.T) {
	if len(container.EngineOps()) == 0 {
		t.Fatal("container.EngineOps is empty")
	}
	for _, word := range []string{"podman", "docker"} {
		cap, ok := engineDescribeFor(word)
		if !ok {
			t.Fatalf("engineDescribeFor(%q): the contract served no capability", word)
		}
		if string(cap.Name) != word || cap.Binary == "" {
			t.Fatalf("engineDescribeFor(%q) = %+v, want Name=%q and a non-empty Binary", word, cap, word)
		}
	}
	if _, ok := engineDescribeFor("not-an-engine"); ok {
		t.Fatal("engineDescribeFor(not-an-engine) resolved — the driver table is not word-scoped")
	}
	if bin := hostEngineBinary(); bin == "" {
		t.Fatal("hostEngineBinary() returned empty")
	}
}
