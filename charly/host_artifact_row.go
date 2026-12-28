package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// hostArtifactRow answers `get artifact`: the directory that holds a built or fetched image, the same one each time
// (D-PROTO-22).
func hostArtifactRow(ctx context.Context, digest spec.Digest, headerJSON []byte) (spec.Directory, error) {
	if _, err := permitStore(ctx, "artifact", headerJSON); err != nil {
		return "", err
	}
	store, err := storekit.Open()
	if err != nil {
		return "", callerror.Errorf("unavailable", "artifact: %s", err)
	}
	dir, there, err := artifactIn(store, digest)
	if err == nil && !there {
		err = callerror.Errorf("not_found", "the store holds no artifact %s", digest)
	}
	return spec.Directory(dir), err
}

// artifactIn is the view of an artifact, and whether the store has it. Only the user can enter the directory the views
// stand in.
func artifactIn(store *storekit.Store, digest spec.Digest) (dir string, there bool, err error) {
	entry, there, err := store.LookupEntry(string(digest))
	if err != nil || !there || entry.MediaType != storekit.MediaTypeArtifact {
		return "", false, err
	}
	cache, err := storeroot.Dir(storeroot.RootCache)
	if err != nil {
		return "", false, err
	}
	dir = filepath.Join(cache, "artifact", strings.TrimPrefix(entry.Tree, "sha256:"))
	return dir, true, store.ViewTree(entry.Tree, dir)
}

// hostPutArtifact answers `put artifact`: it takes in what a plugin made in the call of a method that makes one, under
// the key core gave that call (D-PROTO-22).
func hostPutArtifact(ctx context.Context, dir spec.Directory, headerJSON []byte) (spec.Digest, error) {
	call, err := permitStore(ctx, "artifact", headerJSON)
	if err != nil {
		return "", err
	}
	if call.Artifact == "" {
		return "", callerror.Errorf("unmet", "artifact: the call %s of %s makes none (D-PROTO-22)", call.Method, call.Key)
	}
	store, err := storekit.Open()
	if err != nil {
		return "", callerror.Errorf("unavailable", "artifact: %s", err)
	}
	if err := store.PutArtifact(string(call.Artifact), string(dir)); err != nil {
		if errors.Is(err, storekit.ErrInvalidArtifact) {
			return "", callerror.Errorf("invalid", "%s", err)
		}
		return "", err
	}
	return call.Artifact, nil
}
