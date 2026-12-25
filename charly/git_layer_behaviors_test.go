package main

import (
	"testing"
)

// TestGitClientIsSingleton: a client for each call would lose the cache.
func TestGitClientIsSingleton(t *testing.T) {
	a := gitClient()
	b := gitClient()
	if a == nil {
		t.Fatal("gitClient() returned nil")
	}
	if a != b {
		t.Error("gitClient() returned distinct instances; the cache would be discarded per call")
	}
}
