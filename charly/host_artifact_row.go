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
// (D-PROTO-28).
func hostArtifactRow(ctx context.Context, digest spec.Digest, headerJSON []byte) (spec.Directory, error) {
	if _, err := servedCall(ctx, "get artifact", headerJSON); err != nil {
		return "", err
	}
	store, err := storekit.Open()
	if err != nil {
		return "", callerror.Errorf("unavailable", "artifact: %s", err)
	}
	dir, err := heldArtifact(store, digest)
	return spec.Directory(dir), err
}

// heldArtifact is the view of an artifact that the store has to have.
func heldArtifact(store *storekit.Store, digest spec.Digest) (string, error) {
	dir, there, err := artifactIn(store, digest)
	if err == nil && !there {
		err = callerror.Errorf("not_found", "the store holds no artifact %s", digest)
	}
	return dir, err
}

// artifactIn is the view of an artifact, and whether the store has it. Only the user can enter the directory the views
// stand in.
func artifactIn(store *storekit.Store, digest spec.Digest) (dir string, there bool, err error) {
	entry, there, err := store.LookupEntry(string(digest))
	if err != nil || !there { // only an artifact has a digest as its key
		return "", false, err
	}
	cache, err := storeroot.Dir(storeroot.RootCache)
	if err != nil {
		return "", false, err
	}
	dir = filepath.Join(cache, "artifact", strings.TrimPrefix(entry.Tree, "sha256:"))
	return dir, true, store.ViewTree(entry.Tree, dir)
}

// keepArtifact gives the artifact that a call put under its staging key the key core derived for it. Only a call that
// succeeded comes here, so an artifact under its digest is a built one, and the first one stays.
func keepArtifact(store *storekit.Store, staging string, digest spec.Digest) error {
	entry, there, err := store.LookupEntry(staging)
	if err != nil {
		return err
	}
	if !there {
		return callerror.Errorf("internal", "the build answers an artifact it did not put into the store")
	}
	written, err := store.Writing()
	if err != nil {
		return err
	}
	defer func() { _ = written() }()
	if _, kept, err := store.LookupEntry(string(digest)); err != nil || kept {
		return err
	}
	entry.Key = string(digest)
	_, err = store.PutEntry(*entry)
	return err
}

// hostPutArtifact answers `put artifact`: it takes in what a plugin made in the call of a method that makes one, under
// the staging key of that call (D-PROTO-29).
func hostPutArtifact(ctx context.Context, dir spec.Directory, headerJSON []byte) (spec.Digest, error) {
	call, err := servedCall(ctx, "put artifact", headerJSON)
	if err != nil {
		return "", err
	}
	if call.Artifact == "" {
		return "", callerror.Errorf("unmet", "artifact: the call of %s makes none (D-PROTO-29)", call.Key)
	}
	store, err := storekit.Open()
	if err != nil {
		return "", callerror.Errorf("unavailable", "artifact: %s", err)
	}
	if err := store.PutArtifact(call.Staging, string(dir)); err != nil {
		if errors.Is(err, storekit.ErrInvalidArtifact) {
			return "", callerror.Errorf("invalid", "%s", err)
		}
		return "", err
	}
	return call.Artifact, nil
}
