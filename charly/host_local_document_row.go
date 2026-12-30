package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/opencharly/spec/atomicfile"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// readLocalDocument is the local document as it stands, with its digest. A host without one has an empty one.
func readLocalDocument(file string) (spec.LocalDocument, error) {
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return spec.LocalDocument{}, callerror.Errorf("unavailable", "local_document: %s", err)
	}
	return spec.LocalDocument{
		Content: spec.Base64(base64.StdEncoding.EncodeToString(data)), Read: spec.Digest(contentDigest(data)),
	}, nil
}

// hostGetLocalDocument answers `get` of `local_document` (D-PROTO-19).
func hostGetLocalDocument(ctx context.Context, headerJSON []byte) (spec.LocalDocument, error) {
	if _, err := servedCall(ctx, "get local_document", headerJSON); err != nil {
		return spec.LocalDocument{}, err
	}
	file, err := localDocument()
	if err != nil {
		return spec.LocalDocument{}, err
	}
	return readLocalDocument(file)
}

// hostPutLocalDocument answers `put` of `local_document` (D-PROTO-19): it writes a document that loads, in the
// place of the one the caller has read.
func hostPutLocalDocument(ctx context.Context, doc spec.LocalDocument, headerJSON []byte) (spec.Digest, error) {
	call, err := servedCall(ctx, "put local_document", headerJSON)
	if err != nil {
		return "", err
	}
	ctx, end := call.within(ctx)
	defer end()
	file, err := localDocument()
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(string(doc.Content))
	if err != nil {
		return "", callerror.Errorf("invalid", "local_document: %s", err)
	}
	// Judging a document can fetch what it names, so it is done before the lock is taken.
	if err := unchangedSince(file, doc.Read); err != nil {
		return "", err
	}
	if err := judgeLocalDocument(ctx, file, data); err != nil {
		if over := ctx.Err(); over != nil {
			return "", fmt.Errorf("local_document: %w", over)
		}
		if err := unchangedSince(file, doc.Read); err != nil {
			return "", err // another one wrote while this one was judged
		}
		return "", callerror.Errorf("invalid", "the new local document does not load:\n%s", err)
	}
	return replaceLocalDocument(ctx, file, data, doc.Read)
}

// unchangedSince answers `conflict` when the local document is no longer the one with the digest read.
func unchangedSince(file string, read spec.Digest) error {
	now, err := readLocalDocument(file)
	if err != nil {
		return err
	}
	if now.Read != read {
		return callerror.Errorf("conflict", "%s has changed since it was read", file)
	}
	return nil
}

// replaceLocalDocument compares and writes in one step that no other `put` comes between.
func replaceLocalDocument(ctx context.Context, file string, data []byte, read spec.Digest) (digest spec.Digest, err error) {
	err = replaceDocuments(ctx, "local_document", newDocument{File: file, Read: read, Data: data})
	if err != nil {
		return "", err
	}
	return spec.Digest(contentDigest(data)), nil
}

// newDocument is what is to stand in File in the place of what was read there.
type newDocument struct {
	File string
	Read spec.Digest
	Data []byte
}

// replaceDocuments writes documents if none of them has changed since it was read, in one step that no other one with
// the same lock comes between. A document that is a link stays one: what it points to is replaced.
func replaceDocuments(ctx context.Context, lock string, documents ...newDocument) (err error) {
	release, err := lockHost(ctx, lock)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	for _, d := range documents {
		if err := unchangedSince(d.File, d.Read); err != nil {
			return err
		}
	}
	for _, d := range documents {
		if err := writeDocument(d.File, d.Data); err != nil {
			return callerror.Errorf("unavailable", "%s: %s", lock, err)
		}
	}
	return nil
}

func writeDocument(file string, data []byte) error {
	mode := fs.FileMode(0o600)
	target, err := filepath.EvalSymlinks(file)
	if errors.Is(err, fs.ErrNotExist) {
		target, err = file, nil
	} else if err == nil {
		var info fs.FileInfo
		if info, err = os.Stat(target); err == nil {
			mode = info.Mode().Perm()
		}
	}
	if err != nil {
		return err
	}
	// The first write on a machine finds no config directory.
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(target, data, mode)
}

// judgeLocalDocument runs the stages up to Validate over data as the local document in file (D-PROTO-19).
func judgeLocalDocument(ctx context.Context, file string, data []byte) error {
	loaded, err := linkLocalDocument(ctx, file, data)
	if err != nil {
		return err
	}
	return loaded.validateKept(ctx)
}

// linkLocalDocument is data as the local document in file, with the repositories it imports, before it is validated.
func linkLocalDocument(ctx context.Context, file string, data []byte) (*loadedProject, error) {
	root, err := readProjectDocument(file, data, gitRepoSource(ctx), fetchProject(ctx))
	if err != nil {
		return nil, err
	}
	registered, err := registerProjects(root, builtinPlugins, gitRepoSource(ctx))
	if err != nil {
		return nil, err
	}
	return registered.load(file, askKind)
}
