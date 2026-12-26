package main

// read_refs.go answers what the Read stage names: the files of a repository at a tag or a rev.

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

// refreshTags is the option `--refresh` of this command line. It is set before the project is read.
var refreshTags bool

// repositories answers every reference of this process, so all of it sees the same rev of a tag.
var repositories = sync.OnceValues(func() (*repository.Repositories, error) { return repository.Open(refreshTags) })

// repositoryFiles is where the files of a repository stand, and the rev they are. An override's working tree
// has no rev, and nothing of it is stored (D-REF-9).
func repositoryFiles(ctx context.Context, repo, at string) (string, spec.Rev, error) {
	if dir, overridden, err := repoOverrideRootFor(repo); err != nil || overridden {
		return dir, "", err
	}
	known, err := repositories()
	if err != nil {
		return "", "", err
	}
	files, err := known.At(ctx, repository.Reference{Repo: repo, At: at})
	return files.Dir, spec.Rev(files.Rev), err
}

// prepareRepositories gets several repositories at the same time. An error waits for the caller that needs the
// repository, and an overridden one is not asked for.
func prepareRepositories(ctx context.Context, refs []repository.Reference) {
	known, err := repositories()
	if err != nil {
		return
	}
	var fetched []repository.Reference
	for _, ref := range refs {
		if _, overridden, err := repoOverrideRootFor(ref.Repo); err == nil && !overridden {
			fetched = append(fetched, ref)
		}
	}
	known.Prepare(ctx, fetched)
}

// repoOverrideRootFor answers whether repoPath is served from a local CHARLY_REPO_OVERRIDE tree, and
// the absolute path of it (D-REF-9). An empty repoPath, a plugin with no remote repository, matches no override. A
// malformed entry or a target that is no directory is an error: the override was set on purpose.
func repoOverrideRootFor(repoPath string) (string, bool, error) {
	if repoPath == "" {
		return "", false, nil
	}
	dir, overridden, err := proc.RepoOverrideDir(repoPath, os.Getenv(proc.RepoOverrideEnv))
	if err != nil || !overridden {
		return "", false, err
	}
	dir, err = filepath.Abs(dir)
	return dir, true, err
}
