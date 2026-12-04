package main

import (
	"os"
	"testing"
)

// git_layer_behaviors_test.go — coverage for the git-layer behaviors. Each test fails if its behavior is removed or returns the wrong value;
// the kernel-manifest row and the reverse-channel whitelist entry are registration
// gates, not proofs that these paths compute anything correct.

// ---------------------------------------------------------------------------
// builtinOnlyInvocation — decides whether the prescan skips its remote fetch.
// A mis-firing skip is silent: a builtin would fetch 30+ repos (slow but correct),
// or worse, a non-builtin would SKIP and lose its external command words.
// ---------------------------------------------------------------------------

func TestBuiltinOnlyInvocation(t *testing.T) {
	saved := os.Args
	t.Cleanup(func() { os.Args = saved })

	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"bare charly is help", []string{"charly"}, true},
		{"version", []string{"charly", "version"}, true},
		{"help", []string{"charly", "help"}, true},
		{"--help", []string{"charly", "--help"}, true},
		{"-h", []string{"charly", "-h"}, true},
		{"settings", []string{"charly", "settings"}, true},
		{"ssh", []string{"charly", "ssh"}, true},
		// The discriminating half: these MUST NOT skip, or they lose external words.
		{"build needs external words", []string{"charly", "build"}, false},
		{"check needs external words", []string{"charly", "check", "run", "x"}, false},
		{"config needs external words", []string{"charly", "config"}, false},
		{"start needs external words", []string{"charly", "start"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			os.Args = tc.args
			if got := builtinOnlyInvocation(); got != tc.want {
				t.Errorf("builtinOnlyInvocation(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// gitClient — the process-wide singleton the whole point of this cutover is to
// route through. A per-call client would silently discard the cache and restore
// the 168s status timing this PR exists to fix.
// ---------------------------------------------------------------------------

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
