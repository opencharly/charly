package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// hostDocumentRow answers `get document`: where the documents of the call's project write their nodes and repository
// references, whether or not the project loads (D-PROTO-17).
func hostDocumentRow(ctx context.Context, headerJSON []byte) ([]spec.DocumentReport, error) {
	call, err := servedCall(ctx, "get document", headerJSON)
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	dir := projectOf(ctx).dir
	root, err := projectRoot(dir)
	if err == nil && root == "" {
		err = noProjectError{dir}
	}
	if err != nil {
		return nil, callerror.Errorf("unmet", "document: %s", err)
	}
	documents, err := projectDocumentsIn(ctx, root, builtinPlugins, gitRepoSource(ctx), fetchProject(ctx))
	if err != nil {
		return nil, fmt.Errorf("document: %w", err)
	}
	return documents, nil
}

// hostReleaseRow answers `get release`: the newest release of a repository, as its host lists it at the time of the
// request (D-PROTO-18).
func hostReleaseRow(ctx context.Context, repo spec.Repo, headerJSON []byte) (spec.Release, error) {
	call, err := servedCall(ctx, "get release", headerJSON)
	if err != nil {
		return "", err
	}
	ctx, end := call.within(ctx)
	defer end()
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
