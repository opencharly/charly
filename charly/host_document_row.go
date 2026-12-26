package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// hostDocumentRow answers `get document`: where the documents of the call's project write their nodes and repository
// references, whether or not the project loads (D-PROTO-17).
func hostDocumentRow(ctx context.Context, headerJSON []byte) ([]spec.DocumentReport, error) {
	call, err := permitStore(ctx, "document", headerJSON)
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	documents, err := documentsOfThisProject(ctx, "document")
	return documents.Report, err
}

// hostReleaseRow answers `get release`: the newest release of a repository that the call's project names, as its host
// lists it at the time of the request (D-PROTO-18).
func hostReleaseRow(ctx context.Context, repo spec.Repo, headerJSON []byte) (spec.Release, error) {
	call, err := permitStore(ctx, "release", headerJSON)
	if err != nil {
		return "", err
	}
	ctx, end := call.within(ctx)
	defer end()
	documents, err := documentsOfThisProject(ctx, "release")
	if err != nil {
		return "", err
	}
	if !documents.Repos[repo] {
		return "", callerror.Errorf("denied", "release: no document of the project that can be read names the repository %s (D-PROTO-18)", repo)
	}
	hosted, _ := spec.NormalizeRepoSpec(string(repo)) // a #Repo has no version, which is the second it returns
	release, err := newestRelease(ctx, hosted)
	if ended := ctx.Err(); ended != nil {
		return "", fmt.Errorf("release: %s: %w", hosted, ended)
	}
	if errors.Is(err, repository.ErrNoRelease) {
		return "", callerror.Errorf("not_found", "release: %s: %s", hosted, err)
	}
	if err != nil {
		return "", callerror.Errorf("unavailable", "release: %s: %s", hosted, err)
	}
	return spec.Release(release), nil
}

// newestRelease asks the host of a repository for its newest release; a test answers in its place.
var newestRelease = repository.NewestRelease

// documentsOfThisProject reads the documents of the project this process was started in, as they stand: what they write
// and what core can read of it may change between two requests.
func documentsOfThisProject(ctx context.Context, store string) (projectDocuments, error) {
	dir, err := os.Getwd()
	if err != nil {
		return projectDocuments{}, err
	}
	root, err := projectRoot(dir)
	if err == nil && root == "" {
		err = inNoProject(dir)
	}
	if err != nil {
		return projectDocuments{}, callerror.Errorf("unmet", "%s: %s", store, err)
	}
	documents, err := projectDocumentsIn(ctx, root, builtinPlugins, gitRepoSource(ctx), fetchProject(ctx))
	if err != nil {
		return documents, fmt.Errorf("%s: %w", store, err)
	}
	return documents, nil
}
