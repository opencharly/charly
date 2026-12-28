// Package resolved keeps what a tag resolved to: the rev of a repository's, the digest of an image's (D-STORE-5).
package resolved

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/calver"
)

// Tags are the tags of one thing in the content store. With Refresh, one that can move is asked for again.
type Tags struct {
	Store     *storekit.Store
	Refresh   bool
	Of        string // what they are tags of, in the key of each entry
	MediaType string
}

// IsRelease says whether a tag has the CalVer form, which orders by its text.
func IsRelease(tag string) bool {
	version, ok := strings.CutPrefix(tag, "v")
	if ok {
		_, ok = calver.ParseCalVer(version)
	}
	return ok
}

// Get is what a tag resolved to, or a digest, which has no tag. The name is that of the thing with the tag. Only a tag
// the store does not have, or one a refresh asks for, is asked for. A refresh asks for a CalVer tag, which never moves,
// only when the store has it damaged: then it no longer says what it is.
func (t Tags) Get(ctx context.Context, name, tag string, ask func(context.Context) (string, error)) (string, error) {
	key := storekit.KeyOf(t.Of, name)
	value, ok, err := t.stored(key)
	if err != nil && (!t.Refresh || !errors.Is(err, storekit.ErrDamaged)) {
		return "", err
	}
	if ok && (!t.Refresh || tag == "" || IsRelease(tag)) {
		return value, nil
	}
	if value, err = ask(ctx); err != nil {
		return "", err
	}
	written, err := t.Store.Writing()
	if err != nil {
		return "", err
	}
	defer func() { _ = written() }()
	payload, err := t.Store.PutBlob([]byte(value))
	if err != nil {
		return "", err
	}
	_, err = t.Store.PutEntry(storekit.Entry{
		Key: key, MediaType: t.MediaType, Payload: payload,
		Annotations: map[string]string{storekit.AnnotationRefName: name, storekit.AnnotationCreated: time.Now().UTC().Format(time.RFC3339)},
	})
	return value, err
}

// stored is what an entry has. A refresh in another process may replace the entry between the two reads.
func (t Tags) stored(key string) (value string, ok bool, err error) {
	err = t.Store.Settled(func() error {
		value, ok = "", false
		entry, found, err := t.Store.LookupEntry(key)
		if err != nil || !found {
			return err
		}
		content, err := t.Store.ReadBlob(entry.Payload)
		value, ok = string(content), err == nil
		return err
	})
	return value, ok, err
}
