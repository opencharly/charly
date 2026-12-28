package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

const mediaTypeLoad = "application/vnd.opencharly.load.v1+json"

// loadVerdict is what the kinds said about a load none of them refuses.
type loadVerdict struct {
	Warning []string `json:"warning"`
}

// atRev is the key of a plugin that has a rev; one of a working tree has none.
var atRev = regexp.MustCompile(`@[0-9a-f]{40}$`)

// namedFiles are the repository files the nodes of a project name, each with the `references/` directory beside it:
// a kind may judge a node by them. A path below another root counts too, for no schema says which root it has.
func (p *project) namedFiles() []string {
	names := map[string]bool{}
	for _, doc := range p.Docs {
		for _, top := range doc.Nodes {
			for n := range top.all() {
				schemaWalk{table: p.kinds, relPath: func(at *yaml.Node) {
					names[at.Value], names[path.Join(path.Dir(at.Value), "references")] = true, true
				}}.mapping(n.Body, n.forms)
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// addFile adds what stands at name below dir: the content of a file, that of every file below a directory, or that
// nothing is there.
func addFile(add func(...string), dir, name string) {
	at := filepath.Join(dir, name)
	info, err := os.Stat(at)
	switch {
	case err != nil:
		add(name, "none")
	case info.Mode().IsRegular():
		data, err := os.ReadFile(at)
		add(name, "file", string(data), fmt.Sprint(err))
	case info.IsDir():
		entries, err := os.ReadDir(at)
		add(name, "directory", fmt.Sprint(len(entries), err))
		for _, entry := range entries {
			below := path.Join(name, entry.Name())
			if entry.Type()&fs.ModeSymlink != 0 {
				// A link may lead back to a directory above it, so it is what it names.
				target, err := os.Readlink(filepath.Join(dir, below))
				add(below, "link", target, fmt.Sprint(err))
				continue
			}
			addFile(add, dir, below)
		}
	default:
		add(name, info.Mode().Type().String())
	}
}

// verdictKey is the key of what the kinds said about a load, when none of them asked core for anything. The word
// `load` in its place names verdicts that may rest on an answer of core, and nothing reads them.
func verdictKey(digest spec.Digest) string { return storekit.KeyOf("verdict", string(digest)) }

// recalled is the verdict the store holds for a load of this digest, nil when it holds none or a damaged one: the
// kinds are asked again then, and record stores it again.
func recalled(store *storekit.Store, digest spec.Digest) (*loadVerdict, error) {
	entry, found, err := store.LookupEntry(verdictKey(digest))
	var data []byte
	if found {
		data, err = store.ReadBlob(entry.Payload)
	}
	if errors.Is(err, storekit.ErrDamaged) {
		return nil, nil
	}
	if err != nil || !found {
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
	written, err := store.Writing()
	if err != nil {
		return err
	}
	defer func() { _ = written() }()
	payload, err := store.PutBlob(data)
	if err != nil {
		return err
	}
	_, err = store.PutEntry(storekit.Entry{Key: verdictKey(digest), MediaType: mediaTypeLoad, Payload: payload})
	return err
}
