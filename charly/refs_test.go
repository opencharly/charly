package main

import (
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

// TestCandyRef relocated to candy/plugin-fleet (#55 decoupling, Batch A) — it asserted
// deploykit.CandyRef directly, zero charly dep.

// TestPickCandyVersion relocated to candy/plugin-loader (#55 decoupling; Batch A executed this
// move on Batch C's behalf per the cross-batch file-ownership matrix) — it asserted
// loaderkit.PickCandyVersion directly, zero charly dep.

// TestStripVersion / TestBareRef relocated to candy/plugin-fleet (#55 decoupling, Batch A) —
// they asserted deploykit.StripVersion/BareRef directly, zero charly dep.

func TestParseRemoteRef(t *testing.T) {
	tests := []struct {
		ref      string
		wantRepo string
		wantSub  string
		wantName string
		wantVer  string
	}{
		{"@github.com/org/repo/layers/cuda:v1.0.0", "github.com/org/repo", "layers/cuda", "cuda", "v1.0.0"},
		{"@github.com/org/repo/layers/image:main", "github.com/org/repo", "layers/image", "image", "main"},
		{"@github.com/org/repo/layers/name", "github.com/org/repo", "layers/name", "name", ""},
		{"@github.com/org/repo/image", "github.com/org/repo", "image", "image", ""},
		{"pixi", "", "", "pixi", ""},
	}

	for _, tt := range tests {
		got := spec.ParseRemoteRef(tt.ref)
		if got.RepoPath != tt.wantRepo || got.SubPath != tt.wantSub || got.Name != tt.wantName || got.Version != tt.wantVer {
			t.Errorf("ParseRemoteRef(%q) = {Repo: %q, SubPath: %q, Name: %q, Version: %q}, want {%q, %q, %q, %q}",
				tt.ref, got.RepoPath, got.SubPath, got.Name, got.Version, tt.wantRepo, tt.wantSub, tt.wantName, tt.wantVer)
		}
		if got.Raw != tt.ref {
			t.Errorf("ParseRemoteRef(%q).Raw = %q", tt.ref, got.Raw)
		}
	}
}

// TestIsRemoteCandyRef relocated to candy/plugin-fleet (#55 decoupling, Batch A) — it
// asserted deploykit.IsRemoteCandyRef directly, zero charly dep.

func TestIsRemoteImageRef(t *testing.T) {
	tests := []struct {
		ref  string
		want bool
	}{
		{"ollama", false},
		{"@github.com/org/repo/image", true},
		{"@github.com/org/repo/box:v1.0.0", true},
		{"github.com/org/repo/image", false}, // no @ prefix
	}

	for _, tt := range tests {
		got := spec.IsRemoteImageRef(tt.ref)
		if got != tt.want {
			t.Errorf("IsRemoteImageRef(%q) = %v, want %v", tt.ref, got, tt.want)
		}
	}
}

// TestCandyCopySource was relocated to sdk/deploykit/candy_stage_test.go (K3,
// Bucket-1 dissolution): the dead charly.Generator.candyCopySource wrapper this
// test exercised is gone — deploykit.Generator.CandyCopySource is the live
// production path (candy/plugin-deploy-pod/overlay.go reaches it directly), and
// the sdk-side test now covers it against that Generator directly.

// TestRepoOverrideDir (the CHARLY_REPO_OVERRIDE parser: exact + short-form match, miss,
// multi-pair, and the loud-failure cases) moved to sdk/loaderkit/refs_collect_test.go (K1 unit 4)
// — repoOverrideDir itself relocated there.

// TestEnsureRepoDownloaded_Override proves the override short-circuits the cache
// + remote fetch entirely (offline: no network, ignores the :vTAG version) and
// never migrates the dev's live tree.
func TestEnsureRepoDownloaded_Override(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proc.RepoOverrideEnv, "github.com/foo/bar="+dir)
	got, err := coreEnsureRepoDownloaded("github.com/foo/bar", "v9999.1.1")
	if err != nil {
		t.Fatalf("override should resolve offline, got err: %v", err)
	}
	if got != dir {
		t.Fatalf("want override dir %q, got %q", dir, got)
	}
}
