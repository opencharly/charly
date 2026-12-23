package main

// read_refs.go — core's Read stage ref work (DESIGN §11.1 stage 1: "the project root, its
// discover: documents and its import: closure (each fetched into the store by digest) → documents").
// The refs fetch and canonicalization live here, on the spec refs layer directly (spec/refs,
// spec/proc), so the pre-node fetches core makes (an import: ref, --repo, a plugin manifest's
// repository document, a remote candy or image) never depend on a loader plugin's own fetch seam.

import (
	"fmt"
	"os"

	"path/filepath"

	"strings"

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

// coreCanonicalRef resolves one `import:` ref — a local path, or `@host/org/repo[/sub/path]:version`
// — to its stable cache key and on-disk path: a remote ref is fetched through the cache first; a
// local ref resolves to its absolute path, which is both key and path.
func coreCanonicalRef(ref, baseDir string) (key, path string, err error) {
	if strings.HasPrefix(ref, "@") {
		parsed := spec.ParseRemoteRef(ref)
		version := parsed.Version
		if version == "" {
			branch, e := gitClient().DefaultBranch(refs.RepoGitURL(parsed.RepoPath))
			if e != nil {
				return "", "", fmt.Errorf("resolving default branch for %s: %w", parsed.RepoPath, e)
			}
			version = branch
		}
		cachePath, e := coreEnsureRepoDownloaded(parsed.RepoPath, version)
		if e != nil {
			return "", "", fmt.Errorf("downloading remote ref %q: %w", ref, e)
		}
		return parsed.RepoPath + "@" + version + "/" + parsed.SubPath,
			filepath.Join(cachePath, parsed.SubPath), nil
	}
	p := ref
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, ref)
	}
	abs, e := filepath.Abs(p)
	if e != nil {
		return "", "", fmt.Errorf("resolving %s: %w", ref, e)
	}
	return abs, abs, nil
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
