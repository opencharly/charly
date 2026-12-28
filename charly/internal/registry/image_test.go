package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ocimem"
	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/klauspost/compress/zstd"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/opencharly/sdk/storekit"
)

const repo = "library/box"

var amd64 = v1.Platform{OS: "linux", Architecture: "amd64"}

// server is a registry in memory that counts what is asked of it.
type server struct {
	ociregistry.Interface
	t     *testing.T
	asked int
	gone  digest.Digest // a blob it does not give
	wrong digest.Digest // a blob it gives with other bytes
}

func (s *server) GetTag(ctx context.Context, repo, tag string) (ociregistry.BlobReader, error) {
	s.asked++
	return s.Interface.GetTag(ctx, repo, tag)
}

func (s *server) GetBlob(ctx context.Context, repo string, of digest.Digest) (ociregistry.BlobReader, error) {
	s.asked++
	switch of {
	case s.gone:
		return nil, errors.New("gone")
	case s.wrong:
		blob, err := s.Interface.GetBlob(ctx, repo, of)
		return wrongBlob{blob}, err
	}
	return s.Interface.GetBlob(ctx, repo, of)
}

// wrongBlob has as many bytes as the blob, and others.
type wrongBlob struct{ ociregistry.BlobReader }

func (w wrongBlob) Read(p []byte) (int, error) {
	n, err := w.BlobReader.Read(p)
	for i := range p[:n] {
		p[i] ^= 1
	}
	return n, err
}

func newServer(t *testing.T) *server { return &server{Interface: ocimem.New(), t: t} }

func (s *server) blob(mediaType string, data []byte) v1.Descriptor {
	s.t.Helper()
	of := v1.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
	if _, err := s.PushBlob(s.t.Context(), repo, of, bytes.NewReader(data)); err != nil {
		s.t.Fatal(err)
	}
	return of
}

func (s *server) manifest(tag, mediaType string, value any) digest.Digest {
	s.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		s.t.Fatal(err)
	}
	of, err := s.PushManifest(s.t.Context(), repo, tag, data, mediaType)
	if err != nil {
		s.t.Fatal(err)
	}
	return of.Digest
}

// image pushes an image of these layers.
func (s *server) image(tag string, layers ...[]byte) digest.Digest {
	m := v1.Manifest{MediaType: v1.MediaTypeImageManifest, Config: s.blob(v1.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`))}
	m.SchemaVersion = 2
	for _, layer := range layers {
		m.Layers = append(m.Layers, s.blob(v1.MediaTypeImageLayerGzip, layer))
	}
	return s.manifest(tag, v1.MediaTypeImageManifest, m)
}

func (s *server) images(refresh bool, store *storekit.Store) Images {
	return Images{Store: store, Refresh: refresh, Registry: func(host string) (ociregistry.Interface, error) {
		if host != "example.org" {
			return nil, errors.New("nobody is there")
		}
		return s, nil
	}}
}

func newStore(t *testing.T) *storekit.Store {
	return storekit.OpenStoreDir(filepath.Join(t.TempDir(), "store"))
}

// layer is a packed archive of these files, a name and its content in turn.
func layer(t *testing.T, pack string, files ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	files0 := tar.NewWriter(&out)
	for i := 0; i < len(files); i += 2 {
		if err := files0.WriteHeader(&tar.Header{Name: files[i], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[i+1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := files0.Write([]byte(files[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := files0.Close(); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	switch pack {
	case "gzip":
		w := gzip.NewWriter(&packed)
		if _, err := w.Write(out.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return packed.Bytes()
	case "zstd":
		w, err := zstd.NewWriter(&packed)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(out.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return packed.Bytes()
	}
	return out.Bytes()
}

func (i Images) mustFetch(t *testing.T, name string) string {
	t.Helper()
	key, err := i.Fetch(t.Context(), name, amd64)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// TestAnImageIsFetchedOnce: its key is the digest of its manifest, the registry is asked again on a refresh only, and
// what the store has is not transferred again (D-STORE-5, D-PROTO-22).
func TestAnImageIsFetchedOnce(t *testing.T) {
	s, store := newServer(t), newStore(t)
	same := layer(t, "gzip", "a", "a")
	first := s.image("v1", same, same)
	if got := s.images(false, store).mustFetch(t, "example.org/"+repo+":v1"); got != string(first) {
		t.Errorf("got %s, want %s", got, first)
	}
	entry, ok, err := store.LookupEntry(string(first))
	if err != nil || !ok || entry.Tree == "" {
		t.Fatalf("the store has %+v, %t, %v", entry, ok, err)
	}
	second, asked := s.image("v1", layer(t, "gzip", "b", "b")), s.asked
	if got := s.images(false, store).mustFetch(t, "example.org/"+repo+":v1"); got != string(first) || s.asked != asked {
		t.Errorf("got %s after %d requests more", got, s.asked-asked)
	}
	if got := s.images(true, store).mustFetch(t, "example.org/"+repo+":v1"); got != string(second) {
		t.Errorf("a refresh gives %s, want %s", got, second)
	}
	asked = s.asked
	if got := s.images(true, store).mustFetch(t, "example.org/"+repo+":v1"); got != string(second) || s.asked != asked+1 {
		t.Errorf("a refresh of the same image makes %d requests", s.asked-asked)
	}
	if got := s.images(true, store).mustFetch(t, "example.org/"+repo+"@"+string(first)); got != string(first) {
		t.Errorf("a digest gives %s, want %s", got, first)
	}
	dir := t.TempDir()
	if err := (source{s, ociref.Reference{Repository: repo}}).copyTo(t.Context(), dir, first); err != nil {
		t.Fatal(err)
	}
	if index, err := os.ReadFile(filepath.Join(dir, "index.json")); err != nil || !strings.Contains(string(index), string(first)) {
		t.Errorf("the copy is of another manifest: %s, %v", index, err)
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(store.Dir()), "fetch-*"))
	if err != nil || len(left) > 0 {
		t.Errorf("%q is left, %v", left, err)
	}
}

// TestAnImageInTheFormOfDocker keeps the digest it was fetched by as its key, and stands in the store in the OCI form.
func TestAnImageInTheFormOfDocker(t *testing.T) {
	s := newServer(t)
	data := layer(t, "gzip", "etc/passwd", passwd)
	m := v1.Manifest{MediaType: dockerManifest, Config: s.blob("application/vnd.docker.container.image.v1+json", []byte(`{}`)),
		Layers: []v1.Descriptor{s.blob("application/vnd.docker.image.rootfs.diff.tar.gzip", data)}}
	m.SchemaVersion = 2
	want, store := s.manifest("v1", dockerManifest, m), newStore(t)
	if got := s.images(false, store).mustFetch(t, "example.org/"+repo+":v1"); got != string(want) {
		t.Errorf("got %s, want %s", got, want)
	}
	if entry, there, err := store.LookupEntry(string(want)); err != nil || !there || entry.MediaType != storekit.MediaTypeArtifact {
		t.Errorf("the store has %+v, %t, %v", entry, there, err)
	}
	dir := t.TempDir()
	if err := (source{s, ociref.Reference{Repository: repo}}).copyTo(t.Context(), dir, want); err != nil {
		t.Fatal(err)
	}
	if _, there, err := AccountOf(dir, "ada"); err != nil || !there {
		t.Errorf("no account of it: %t, %v", there, err)
	}
}

func TestAnIndexGivesTheImageOfThePlatform(t *testing.T) {
	s := newServer(t)
	mine, other := s.image("", layer(t, "", "a", "amd64")), s.image("", layer(t, "", "a", "arm"))
	index := v1.Index{MediaType: v1.MediaTypeImageIndex, Manifests: []v1.Descriptor{
		{MediaType: v1.MediaTypeImageManifest, Digest: other, Size: 1},
		{MediaType: v1.MediaTypeImageManifest, Digest: other, Size: 1, Platform: &v1.Platform{OS: "linux", Architecture: "arm", Variant: "v7"}},
		{MediaType: v1.MediaTypeImageManifest, Digest: mine, Size: 1, Platform: &amd64},
	}}
	index.SchemaVersion = 2
	at := s.manifest("latest", v1.MediaTypeImageIndex, index)
	images := s.images(false, newStore(t))
	for _, name := range []string{"example.org/" + repo, "example.org/" + repo + "@" + string(at)} {
		if got := images.mustFetch(t, name); got != string(mine) {
			t.Errorf("%s: got %s, want %s", name, got, mine)
		}
	}
	for variant, want := range map[string]string{"v7": "", "v6": "invalid: it has no image for linux/arm/v6, only for linux/arm/v7, linux/amd64"} {
		got, err := images.Fetch(t.Context(), "example.org/"+repo, v1.Platform{OS: "linux", Architecture: "arm", Variant: variant})
		if want == "" && (err != nil || got != string(other)) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %s, %v, want %q", variant, got, err, want)
		}
	}
}

func TestAnImageThatIsNotWholeIsNotStored(t *testing.T) {
	const name = "example.org/" + repo + ":v1"
	for what, change := range map[string]func(*server, v1.Descriptor){
		"gone":           func(s *server, d v1.Descriptor) { s.gone = d.Digest },
		"digest":         func(s *server, d v1.Descriptor) { s.wrong = d.Digest },
		"bytes or more":  func(s *server, d v1.Descriptor) { d.Size--; s.of(d) },
		"no such":        func(s *server, _ v1.Descriptor) { s.Interface = ocimem.New() },
		"its manifest: ": func(s *server, _ v1.Descriptor) { s.manifest("v1", v1.MediaTypeImageManifest+"+x", []string{}) },
		"its index: ":    func(s *server, _ v1.Descriptor) { s.manifest("v1", dockerList, []string{}) },
		"has more than": func(s *server, _ v1.Descriptor) {
			s.manifest("v1", v1.MediaTypeImageManifest+"+x", v1.Manifest{Annotations: map[string]string{"a": strings.Repeat("a", maxManifest)}})
		},
		"nobody is there":   nil,
		"invalid reference": nil,
	} {
		s, store := newServer(t), newStore(t)
		data := layer(t, "gzip", "a", "a")
		s.image("v1", data)
		at := name
		switch what {
		case "nobody is there":
			at = "example.com/a:b"
		case "invalid reference":
			at = "no reference"
		default:
			change(s, v1.Descriptor{MediaType: v1.MediaTypeImageLayerGzip, Digest: digest.FromBytes(data), Size: int64(len(data))})
		}
		key, err := s.images(false, store).Fetch(t.Context(), at, amd64)
		if err == nil || what != "no such" && !strings.Contains(err.Error(), what) {
			t.Errorf("%s: got %s, %v", what, key, err)
		}
		if entries, _ := filepath.Glob(filepath.Join(filepath.Dir(store.Dir()), "fetch-*")); len(entries) > 0 {
			t.Errorf("%s: %q is left", what, entries)
		}
	}
}

// TestABlobIsNamedByADigest: a manifest cannot say where on the disk a blob goes.
func TestABlobIsNamedByADigest(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []digest.Digest{"a", "sha256:../../a", ""} {
		if err := write(dir, name, strings.NewReader("a"), 1); err == nil || !strings.HasPrefix(err.Error(), "invalid: ") {
			t.Errorf("%q: got %v", name, err)
		}
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) > 0 {
		t.Errorf("%v is written, %v", left, err)
	}
}

// of pushes an image whose manifest says this of its layer.
func (s *server) of(d v1.Descriptor) {
	m := v1.Manifest{MediaType: v1.MediaTypeImageManifest, Config: s.blob(v1.MediaTypeImageConfig, []byte(`{}`)), Layers: []v1.Descriptor{d}}
	m.SchemaVersion = 2
	s.manifest("v1", v1.MediaTypeImageManifest, m)
}

const passwd = "root:x:0:0:root:/root:/bin/sh\nada:x:1000:100::/home/ada:/bin/sh\n"

func TestAnAccountIsThatOfTheLastLayerThatHasTheFile(t *testing.T) {
	for what, c := range map[string]struct {
		layers [][]byte
		want   Account
		there  bool
	}{
		"gzip":        {[][]byte{layer(t, "gzip", "etc/passwd", passwd), layer(t, "gzip", "other", "x")}, Account{"1000", "100", "/home/ada"}, true},
		"zstd":        {[][]byte{layer(t, "zstd", "a", "a", "./etc/passwd", passwd)}, Account{"1000", "100", "/home/ada"}, true},
		"not packed":  {[][]byte{layer(t, "", "/etc/passwd", passwd)}, Account{"1000", "100", "/home/ada"}, true},
		"removed":     {[][]byte{layer(t, "", "etc/passwd", passwd), layer(t, "", "etc/passwd", "root:x:0:0:root:/root:/bin/sh\nshort\n")}, Account{}, false},
		"no passwd":   {[][]byte{layer(t, "", "a", "b")}, Account{}, false},
		"empty layer": {[][]byte{layer(t, "", "etc/passwd", passwd), {}}, Account{"1000", "100", "/home/ada"}, true},
	} {
		got, there, err := AccountOf(layout(t, c.layers...), "ada")
		if err != nil || got != c.want || there != c.there {
			t.Errorf("%s: got %+v, %t, %v", what, got, there, err)
		}
	}
	for what, broken := range map[string][]byte{"gzip": {0x1f, 0x8b, 0, 0, 0}, "tar": []byte("no archive at all"), "zstd": {0x28, 0xb5, 0x2f, 0xfd, 0xff}} {
		if _, _, err := AccountOf(layout(t, broken), "ada"); err == nil {
			t.Errorf("a broken layer of the kind %s has no error", what)
		}
	}
	dir := layout(t, layer(t, "", "a", "b"))
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AccountOf(dir, "ada"); err == nil || !strings.Contains(err.Error(), "holds 0 images") {
		t.Errorf("got %v", err)
	}
	if _, _, err := AccountOf(t.TempDir(), "ada"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a directory without an image: got %v", err)
	}
}

// layout is the directory of an image of these layers.
func layout(t *testing.T, layers ...[]byte) string {
	t.Helper()
	s, dir := newServer(t), t.TempDir()
	if err := (source{s, ociref.Reference{Repository: repo}}).copyTo(t.Context(), dir, s.image("", layers...)); err != nil {
		t.Fatal(err)
	}
	return dir
}
