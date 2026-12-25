package main

// read_refs.go — the fetch of a remote project for `--repo`, on spec/refs and spec/proc.

import (
	"fmt"
	"os"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/refs"
	"github.com/opencharly/spec/spec"
)

// coreEnsureRepoDownloaded fetches repoPath@version through the spec refs layer and returns the
// local cache directory. CHARLY_REPO_OVERRIDE and an immutable cache hit short-circuit the network;
// a mutable ref (a branch) re-resolves against its current commit through refs.DownloadRepo.
func coreEnsureRepoDownloaded(repoPath, version string) (string, error) {
	if dir, ok, err := proc.RepoOverrideDir(repoPath, os.Getenv(proc.RepoOverrideEnv)); err != nil {
		return "", err
	} else if ok {
		return dir, nil
	}
	cached, err := refs.IsRepoCached(repoPath, version)
	if err != nil {
		return "", err
	}
	if cached && !refs.IsMutableRef(version) {
		return refs.RepoCachePath(repoPath, version)
	}
	return refs.DownloadRepo(repoPath, version)
}

// coreResolveProjectRepo turns a `--repo` spec ("owner/repo", "owner/repo@ref", a host-qualified
// repo) into a local cache path the caller can chdir into.
func coreResolveProjectRepo(repoSpec string) (string, error) {
	if repoSpec == "" {
		return "", fmt.Errorf("empty --repo spec")
	}
	repoPath, version := spec.NormalizeRepoSpec(repoSpec)
	if repoPath == "" {
		return "", fmt.Errorf("invalid --repo spec %q", repoSpec)
	}
	if version == "" {
		branch, err := gitClient().DefaultBranch(refs.RepoGitURL(repoPath))
		if err != nil {
			return "", fmt.Errorf("resolving default branch for %s: %w", repoPath, err)
		}
		version = branch
	}
	return coreEnsureRepoDownloaded(repoPath, version)
}
