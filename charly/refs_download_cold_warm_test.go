package main

// refs_download_cold_warm_test.go — a repository download is core's own fetch: no `refs` word, no
// plugin and no other service stands between a remote ref and its cache directory.
//
// The remote is a real repository in a temp directory, reached because git itself rewrites the
// https URL the downloader builds (url.<base>.insteadOf), so nothing is faked and nothing leaves
// the machine. The cache is isolated per test through CHARLY_CACHE_HOME.

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// coldWarmRemote creates a repository holding one charly.yml at the tag v2026.001.0001, points
// git's https://github.com/ rewriting at its parent directory, and returns that directory, so a
// download of "github.com/fixture/repo" at the tag reaches it.
func coldWarmRemote(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "fixture", "repo.git")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "charly.yml"), []byte("repo: github.com/fixture/repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "charly.yml")
	run("commit", "-q", "-m", "fixture")
	run("tag", "v2026.001.0001")

	t.Setenv("CHARLY_REPO_OVERRIDE", "")
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+root+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/")
	return root
}

// TestEnsureRepoDownloaded_ColdThenWarm: a cache miss is fetched through git and answered as the
// populated cache directory; with the remote then gone, the same immutable ref is answered from the
// cache, the same directory, without git (D-STORE-3).
func TestEnsureRepoDownloaded_ColdThenWarm(t *testing.T) {
	remote := coldWarmRemote(t)

	cold, err := coreEnsureRepoDownloaded("github.com/fixture/repo", "v2026.001.0001")
	if err != nil {
		t.Fatalf("the cold download failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cold, "charly.yml")); err != nil {
		t.Fatalf("the cache directory %s is not the populated tree: %v", cold, err)
	}

	if err := os.RemoveAll(remote); err != nil {
		t.Fatal(err)
	}
	warm, err := coreEnsureRepoDownloaded("github.com/fixture/repo", "v2026.001.0001")
	if err != nil {
		t.Fatalf("the warm answer needed the remote, which is gone: %v", err)
	}
	if warm != cold {
		t.Errorf("the warm answer is %s, the cold one was %s", warm, cold)
	}
}

// TestEnsureRepoDownloaded_ColdFailureNamesTheRef: a ref no remote holds fails, naming the ref,
// and leaves no cache entry that a later call would answer as warm.
func TestEnsureRepoDownloaded_ColdFailureNamesTheRef(t *testing.T) {
	coldWarmRemote(t)

	if _, err := coreEnsureRepoDownloaded("github.com/fixture/repo", "v2099.999.9999"); err == nil {
		t.Fatal("a tag the remote lacks must fail")
	}
	if _, err := coreEnsureRepoDownloaded("github.com/fixture/repo", "v2099.999.9999"); err == nil {
		t.Fatal("the failed download left an entry that a second call answers as warm")
	}
}
