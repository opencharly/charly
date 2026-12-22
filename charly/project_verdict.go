package main

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// loadStoreName names the store tree of the load results (D-STORE-3).
const loadStoreName = "load"

const mediaTypeLoad = "application/vnd.opencharly.load.v1+json"

// loadVerdict is what the kinds said about a load none of them refuses.
type loadVerdict struct {
	Warning []string `json:"warning"`
}

// atRev is the key of a plugin that has a rev; one of a working tree has none.
var atRev = regexp.MustCompile(`@[0-9a-f]{40}$`)

// recalled is the verdict the store holds for a load of this digest, nil when it holds none.
func recalled(store *storekit.Store, digest spec.Digest) (*loadVerdict, error) {
	entry, found, err := store.LookupEntry(string(digest))
	if err != nil || !found {
		return nil, err
	}
	data, err := store.ReadBlob(entry.Payload)
	if err != nil {
		return nil, err
	}
	var verdict loadVerdict
	if err := json.Unmarshal(data, &verdict); err != nil {
		return nil, fmt.Errorf("load %s: %w", digest, err)
	}
	return &verdict, nil
}

// record keeps a verdict for the next load of this digest.
func record(store *storekit.Store, digest spec.Digest, verdict loadVerdict) error {
	data, err := json.Marshal(verdict)
	if err != nil {
		return err
	}
	payload, err := store.PutBlob(data)
	if err != nil {
		return err
	}
	_, err = store.PutEntry(storekit.Entry{Key: string(digest), MediaType: mediaTypeLoad, Payload: payload})
	return err
}
