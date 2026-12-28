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
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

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
	for _, layer := range slices.Backward(manifest.Layers) { // the last one that has the file has it as it is
		data, there, err := fileOf(dir, layer.Digest, "etc/passwd")
		if err != nil {
			return Account{}, false, fmt.Errorf("the layer %s: %w", layer.Digest, err)
		}
		if !there {
			continue
		}
		for line := range strings.Lines(string(data)) {
			if field := strings.Split(strings.TrimSpace(line), ":"); len(field) == 7 && field[0] == name {
				return Account{UID: field[2], GID: field[3], Home: field[5]}, true, nil
			}
		}
		return Account{}, false, nil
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

// fileOf is a file of a layer.
func fileOf(dir string, layer digest.Digest, name string) (data []byte, there bool, err error) {
	file, err := os.Open(blob(dir, layer))
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	unpacked, end, err := unpack(file)
	if err != nil {
		return nil, false, err
	}
	defer end()
	for files := tar.NewReader(unpacked); ; {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if path.Clean("/"+header.Name) == "/"+name && header.Typeflag == tar.TypeReg {
			data, err := io.ReadAll(files)
			return data, true, err
		}
	}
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
