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

// builtType marks the entry that says a build made an artifact: it is there from `put` on, also when the build then
// fails, and only one that succeeded is not run again.
const builtType = "application/vnd.opencharly.built"

func isBuilt(store *storekit.Store, digest spec.Digest) (bool, error) {
	_, marked, err := store.LookupEntry("built/" + string(digest))
	if err != nil || !marked {
		return false, err
	}
	_, there, err := artifactIn(store, digest)
	return there, err
}

func markBuilt(store *storekit.Store, digest spec.Digest) error {
	written, err := store.Writing()
	if err != nil {
		return err
	}
	defer func() { _ = written() }()
	payload, err := store.PutBlob([]byte(digest))
	if err != nil {
		return err
	}
	_, err = store.PutEntry(storekit.Entry{Key: "built/" + string(digest), MediaType: builtType, Payload: payload})
	return err
}

// hostPutArtifact answers `put artifact`: it takes in what a plugin made in the call of a method that makes one, under
// the key core gave that call (D-PROTO-29).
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
	if err := store.PutArtifact(string(call.Artifact), string(dir)); err != nil {
		if errors.Is(err, storekit.ErrInvalidArtifact) {
			return "", callerror.Errorf("invalid", "%s", err)
		}
		return "", err
	}
	return call.Artifact, nil
}
