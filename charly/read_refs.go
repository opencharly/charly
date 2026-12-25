package main

// read_refs.go fetches what the Read stage names: a repository at a tag or a rev.

import (
	"os"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/refs"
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

// repoOverrideRootFor answers whether repoPath is served from a local CHARLY_REPO_OVERRIDE tree, and
// which one (D-REF-9). An empty repoPath, a plugin with no remote repository, matches no override. A
// malformed entry or a target that is no directory is an error: the override was set on purpose.
func repoOverrideRootFor(repoPath string) (string, bool, error) {
	if repoPath == "" {
		return "", false, nil
	}
	return proc.RepoOverrideDir(repoPath, os.Getenv(proc.RepoOverrideEnv))
}
