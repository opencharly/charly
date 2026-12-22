package main

// mustWrite writes a fixture. A write that failed silently would let a test pass on an empty tree, so an error is
// fatal.

import (
	"os"
	"testing"
)

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
