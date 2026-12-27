package main

import (
	"errors"
	"sync"

	"github.com/opencharly/sdk/storekit"
)

// heldContent is the store for content that core gives a command by its digest (D-PROTO-21, D-STORE-3). A running command
// uses what it stores there until charly ends, so a sweep leaves it alone (D-STORE-7). The end of one call would be too
// early, because a plugin gives the digest to its caller, which reads the content afterwards.
type heldContent struct{ *storekit.Store }

// contentHolds are the holds of this process, by the path of the blob. They end with it.
var contentHolds = struct {
	sync.Mutex
	release map[string]func() error
}{release: map[string]func() error{}}

// PutBlob stores a content and holds it.
func (s heldContent) PutBlob(data []byte) (dgst string, err error) {
	written, err := s.Writing()
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, written()) }()
	if dgst, err = s.Store.PutBlob(data); err != nil {
		return "", err
	}
	path, err := s.BlobPath(dgst)
	if err != nil {
		return "", err
	}
	contentHolds.Lock()
	defer contentHolds.Unlock()
	release, err := s.HoldBlob(dgst)
	if err != nil {
		return "", err
	}
	// Storing a damaged blob again gives it a new file, so the newest hold is the one that counts.
	if before := contentHolds.release[path]; before != nil {
		err = before()
	}
	contentHolds.release[path] = release
	return dgst, err
}
