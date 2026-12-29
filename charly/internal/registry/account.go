package registry

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/opencharly/spec/callerror"
)

// maxAccounts is the most a file of accounts of an image may have: it comes from a layer nobody has looked into.
const maxAccounts = 1 << 20

// Account is an account of an image, as its /etc/passwd has it.
type Account struct{ UID, GID, Home string }

// AccountOf finds an account of the image in the directory dir, an OCI Image Layout. It says false when the image has
// no account of that name.
func AccountOf(dir, name string) (Account, bool, error) {
	var index v1.Index
	var manifest v1.Manifest
	if err := readJSON(filepath.Join(dir, v1.ImageIndexFile), &index); err != nil {
		return Account{}, false, err
	}
	if len(index.Manifests) != 1 {
		return Account{}, false, fmt.Errorf("%s holds %d images, not one", dir, len(index.Manifests))
	}
	if err := readJSON(blob(dir, index.Manifests[0].Digest), &manifest); err != nil {
		return Account{}, false, err
	}
	data, err := image{dir, manifest.Layers}.file("/etc/passwd", len(manifest.Layers), 0)
	if err != nil {
		return Account{}, false, err
	}
	for line := range strings.Lines(string(data)) {
		if field := strings.Split(strings.TrimSpace(line), ":"); len(field) == 7 && field[0] == name {
			return Account{UID: field[2], GID: field[3], Home: field[5]}, true, nil
		}
	}
	return Account{}, false, nil
}

func readJSON(at string, into any) error {
	data, err := os.ReadFile(at)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// image is the layers of an image in an OCI Image Layout.
type image struct {
	dir   string
	layer []v1.Descriptor
}

// maxLinks is how many links lead to a file at most, as in Linux.
const maxLinks = 40

// file is what the file at a path of the first upTo layers holds, nothing when there is none: that of the last layer
// that has it, unless a later one deletes it.
func (i image) file(at string, upTo, links int) ([]byte, error) {
	if links > maxLinks {
		return nil, callerror.Errorf("invalid", "%s of the image is a link that leads nowhere", at)
	}
	for n := upTo - 1; n >= 0; n-- {
		found, err := i.lookup(i.layer[n].Digest, at)
		switch {
		case err != nil:
			return nil, fmt.Errorf("the layer %s: %w", i.layer[n].Digest, err)
		case found.symlink != "":
			return i.file(found.symlink, len(i.layer), links+1)
		case found.hardlink != "": // it is the file of that name as this layer knows it
			return i.file(found.hardlink, n+1, links+1)
		case found.file || found.deleted:
			return found.data, nil
		}
	}
	return nil, nil
}

// inLayer is what a layer says about a path.
type inLayer struct {
	data              []byte
	file, deleted     bool
	symlink, hardlink string // the path to look at in its place
}

const (
	whiteout = ".wh."         // before the name of what a layer deletes
	opaque   = ".wh..wh..opq" // in a directory that has nothing of the layers below
)

func (i image) lookup(layer digest.Digest, at string) (found inLayer, err error) {
	file, err := os.Open(blob(i.dir, layer))
	if err != nil {
		return found, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	unpacked, end, err := unpack(file)
	if err != nil {
		return found, err
	}
	defer end()
	for files := tar.NewReader(unpacked); ; {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return found, err
		}
		name := path.Clean("/" + header.Name)
		dir, base := path.Split(name)
		if deleted, ok := strings.CutPrefix(base, whiteout); ok {
			// What a layer deletes is of the layers below, so an entry of its own still counts.
			found.deleted = found.deleted || base == opaque && below(at, path.Clean(dir)) || base != opaque && below(at, dir+deleted)
			continue
		}
		if !below(at, name) {
			continue
		}
		rest := strings.TrimPrefix(at, name)
		switch {
		case header.Typeflag == tar.TypeSymlink:
			to := header.Linkname
			if !path.IsAbs(to) {
				to = path.Join(dir, to)
			}
			return inLayer{symlink: path.Join(to, rest)}, nil
		case header.Typeflag == tar.TypeLink && rest == "":
			return inLayer{hardlink: path.Clean("/" + header.Linkname)}, nil
		case header.Typeflag == tar.TypeReg && rest == "":
			data, err := io.ReadAll(io.LimitReader(files, maxAccounts+1))
			if err == nil && len(data) > maxAccounts {
				err = callerror.Errorf("invalid", "%s has more than %d bytes", header.Name, maxAccounts)
			}
			return inLayer{data: data, file: true}, err
		case header.Typeflag != tar.TypeDir || rest == "": // in the place of what the layers below have
			found.deleted = true
		}
	}
}

// below says whether a path is dir or in it.
func below(at, dir string) bool {
	return at == dir || strings.HasPrefix(at, strings.TrimSuffix(dir, "/")+"/")
}

// unpack reads a layer whatever it is packed with: its first bytes say it.
func unpack(from io.Reader) (io.Reader, func(), error) {
	layer := bufio.NewReader(from)
	first, err := layer.Peek(4)
	switch {
	case bytes.HasPrefix(first, []byte{0x1f, 0x8b}):
		out, err := gzip.NewReader(layer)
		return out, func() {}, err
	case bytes.Equal(first, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		out, err := zstd.NewReader(layer)
		if err != nil {
			return nil, nil, err
		}
		return out, out.Close, nil
	case errors.Is(err, io.EOF): // shorter than four bytes, so it is no archive
		return layer, func() {}, nil
	}
	return layer, func() {}, err
}
