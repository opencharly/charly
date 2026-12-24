package main

// host_build_remote_image_resolve.go — downloads the repository of a box named by a remote reference, and
// returns the directory and the box's name.

import (
	"context"
	"fmt"
	"os"

	"github.com/opencharly/spec/refs"
	"github.com/opencharly/spec/spec"
)

const remoteImageResolveBuilderKind = "remote-image-resolve"

func hostBuildRemoteImageResolve(_ context.Context, req spec.RemoteImageResolveRequest, _ buildEngineContext) (spec.RemoteImageResolveReply, error) {
	parsed := spec.ParseRemoteRef(req.Ref)
	if parsed.RepoPath == "" || parsed.Name == "" {
		return spec.RemoteImageResolveReply{Error: fmt.Errorf("invalid remote image ref %q: expected @github.com/org/repo/image:version", req.Ref).Error()}, nil
	}
	version := parsed.Version
	if version == "" {
		repoURL := refs.RepoGitURL(parsed.RepoPath)
		tag, err := gitClient().LatestTag(repoURL)
		if err != nil {
			return spec.RemoteImageResolveReply{Error: fmt.Errorf("resolving latest version for %s: %w", parsed.RepoPath, err).Error()}, nil
		}
		version = tag
		fmt.Fprintf(os.Stderr, "Resolved @%s -> %s\n", parsed.RepoPath, version)
	}
	cachePath, err := coreEnsureRepoDownloaded(parsed.RepoPath, version)
	if err != nil {
		return spec.RemoteImageResolveReply{Error: fmt.Errorf("downloading %s:%s: %w", parsed.RepoPath, version, err).Error()}, nil
	}
	return spec.RemoteImageResolveReply{
		CacheDir: cachePath,
		BoxName:  parsed.Name,
	}, nil
}

var _ = func() bool {
	registerHostBuilder(remoteImageResolveBuilderKind, typedHostBuilder(remoteImageResolveBuilderKind, hostBuildRemoteImageResolve))
	return true
}()
