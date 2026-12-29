package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	gone  digest.Digest                   // a blob it does not give
	wrong digest.Digest                   // a blob it gives with other bytes
	other map[digest.Digest]digest.Digest // a manifest it gives in the place of another
}

func (s *server) GetManifest(ctx context.Context, repo string, of digest.Digest) (ociregistry.BlobReader, error) {
	if instead, ok := s.other[of]; ok {
		of = instead
	}
	return s.Interface.GetManifest(ctx, repo, of)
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
	return Images{Store: store, Refresh: refresh, Registry: func(host, _ string) (ociregistry.Interface, error) {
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
	if got := s.images(true, store).mustFetch(t, "example.org/"+repo+":v1"); got != string(second) || s.asked != asked+2 { // the tag, and for which platform it is
		t.Errorf("a refresh of the same image makes %d requests", s.asked-asked)
	}
	s.images(false, store).mustFetch(t, "example.org/"+repo+"@"+string(first))
	asked = s.asked
	if got := s.images(true, store).mustFetch(t, "example.org/"+repo+"@"+string(first)); got != string(first) || s.asked != asked {
		t.Errorf("a refresh of a digest gives %s after %d requests, want %s after none", got, s.asked-asked, first)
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

// TestACalVerTagOfAnImageNeverResolvesAgain, on a refresh neither (D-STORE-5). Any other tag does.
func TestACalVerTagOfAnImageNeverResolvesAgain(t *testing.T) {
	s, store := newServer(t), newStore(t)
	for tag, moves := range map[string]bool{"v2026.276.1100": false, "2026.276.1100": true, "v1": true, "latest": true} {
		first := s.image(tag, layer(t, "gzip", "a", "a"))
		s.images(false, store).mustFetch(t, "example.org/"+repo+":"+tag)
		want, asked := s.image(tag, layer(t, "gzip", "b", "b")), s.asked
		if !moves {
			want = first
		}
		if got := s.images(true, store).mustFetch(t, "example.org/"+repo+":"+tag); got != string(want) || (s.asked != asked) != moves {
			t.Errorf("a refresh of %s gives %s after %d requests, want %s", tag, got, s.asked-asked, want)
		}
	}
}

// TestAnImageInTheFormOfDocker keeps the digest it was fetched by as its key, and stands in the store in the OCI form.
func TestAnImageInTheFormOfDocker(t *testing.T) {
	s := newServer(t)
	data := layer(t, "gzip", "etc/passwd", passwd)
	m := v1.Manifest{MediaType: dockerManifest, Config: s.blob("application/vnd.docker.container.image.v1+json", []byte(`{"architecture":"amd64","os":"linux"}`)),
		Layers: []v1.Descriptor{
			s.blob("application/vnd.docker.image.rootfs.diff.tar.gzip", data),
			s.blob("application/vnd.docker.image.rootfs.diff.tar", layer(t, "", "a", "a")),
			s.blob("application/vnd.docker.image.rootfs.diff.tar.zstd", layer(t, "zstd", "b", "b")),
		}}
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
	var index v1.Index
	var kept v1.Manifest
	if err := errors.Join(readJSON(filepath.Join(dir, "index.json"), &index), readJSON(blob(dir, index.Manifests[0].Digest), &kept)); err != nil {
		t.Fatal(err)
	}
	types := make([]string, 0, len(kept.Layers))
	for _, one := range kept.Layers {
		types = append(types, one.MediaType)
	}
	if want := []string{v1.MediaTypeImageLayerGzip, v1.MediaTypeImageLayer, v1.MediaTypeImageLayerZstd}; !slices.Equal(types, want) {
		t.Errorf("its layers are %q, want %q", types, want)
	}
	m.Layers[1].MediaType = "application/vnd.docker.image.rootfs.foreign.diff.tar.gzip"
	s.manifest("foreign", dockerManifest, m)
	if got, err := s.images(false, store).Fetch(t.Context(), "example.org/"+repo+":foreign", amd64); err == nil || !strings.Contains(err.Error(), "foreign.diff.tar.gzip, which no image of OCI has") {
		t.Errorf("a layer that is elsewhere: %q, %v", got, err)
	}
}

// TestAManifestIsStoredAsItIs: one of OCI is not written anew, so the image keeps the digest of its manifest.
func TestAManifestIsStoredAsItIs(t *testing.T) {
	s, store := newServer(t), newStore(t)
	config := s.blob(v1.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`))
	data := fmt.Appendf(nil, `{ "schemaVersion": 2, "mediaType": %q, "config": {"mediaType": %q, "digest": %q, "size": %d}, "layers": [], "of-another": 1 }`,
		v1.MediaTypeImageManifest, config.MediaType, config.Digest, config.Size)
	of, err := s.PushManifest(t.Context(), repo, "v1", data, v1.MediaTypeImageManifest)
	if err != nil {
		t.Fatal(err)
	}
	s.images(false, store).mustFetch(t, "example.org/"+repo+":v1")
	dir := t.TempDir()
	if err := (source{s, ociref.Reference{Repository: repo}}).copyTo(t.Context(), dir, of.Digest); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(blob(dir, of.Digest)); err != nil || !bytes.Equal(kept, data) {
		t.Errorf("it is stored as %s, %v", kept, err)
	}
}

// TestAnImageIsForAPlatform: a variant counts where one is asked for.
func TestAnImageIsForAPlatform(t *testing.T) {
	arm := v1.Platform{OS: "linux", Architecture: "arm64"}
	arm8 := v1.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}
	for _, c := range []struct {
		has, want v1.Platform
		is        bool
	}{
		{arm8, arm, true}, {arm8, arm8, true}, {arm, arm8, false}, {amd64, arm, false}, {v1.Platform{OS: "windows", Architecture: "arm64"}, arm, false},
	} {
		if got := isPlatform(c.has, c.want); got != c.is {
			t.Errorf("an image for %s is one for %s: %t", platformName(c.has), platformName(c.want), got)
		}
	}
}

// TestTheOneImageOfAReferenceIsForThePlatform: without an index, only its configuration says for which it is.
func TestTheOneImageOfAReferenceIsForThePlatform(t *testing.T) {
	s, store := newServer(t), newStore(t)
	at := s.image("v1", layer(t, "", "a", "a"))
	for _, name := range []string{"example.org/" + repo + ":v1", "example.org/" + repo + "@" + string(at)} {
		got, err := s.images(false, store).Fetch(t.Context(), name, v1.Platform{OS: "linux", Architecture: "arm64"})
		if want := name + ": invalid: it is an image for linux/amd64, and not for linux/arm64"; err == nil || err.Error() != want {
			t.Errorf("got %q, %v, want %s", got, err, want)
		}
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
	m := v1.Manifest{MediaType: v1.MediaTypeImageManifest, Config: s.blob(v1.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`)), Layers: []v1.Descriptor{d}}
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
		"removed":     {[][]byte{layer(t, "", "etc/passwd", passwd), layer(t, "", "etc/passwd", "root:x:0:0:root:/root:/bin/sh\nada\n")}, Account{}, false},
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

// entries is an archive of these headers, each with the content ada's passwd where it is a file.
func entries(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	files := tar.NewWriter(&out)
	for _, header := range headers {
		var content string
		if header.Typeflag == tar.TypeReg {
			content = passwd
		}
		header.Size = int64(len(content))
		if err := files.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := files.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestAnAccountFollowsWhatTheLayersDeleteAndLink, as the file system of a container does.
func TestAnAccountFollowsWhatTheLayersDeleteAndLink(t *testing.T) {
	has := layer(t, "", "etc/passwd", passwd)
	link := func(name, to string) tar.Header {
		return tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: to}
	}
	file := func(name string) tar.Header { return tar.Header{Typeflag: tar.TypeReg, Name: name} }
	for what, c := range map[string]struct {
		layers [][]byte
		there  bool
	}{
		"the file is deleted":              {[][]byte{has, layer(t, "", "etc/.wh.passwd", "")}, false},
		"the directory is deleted":         {[][]byte{has, layer(t, "", ".wh.etc", "")}, false},
		"the directory is new":             {[][]byte{has, layer(t, "", "etc/.wh..wh..opq", "")}, false},
		"the root is new":                  {[][]byte{has, layer(t, "", ".wh..wh..opq", "")}, false},
		"deleted and written again":        {[][]byte{layer(t, "", "etc/passwd", "x"), layer(t, "", "etc/.wh.passwd", "", "etc/passwd", passwd)}, true},
		"deleted, and written by the next": {[][]byte{layer(t, "", ".wh.etc", ""), has}, true},
		"another file is deleted":          {[][]byte{has, layer(t, "", "etc/.wh.passwd-", "", "etcetera/.wh..wh..opq", "")}, true},
		"a directory is in its place":      {[][]byte{has, entries(t, tar.Header{Typeflag: tar.TypeDir, Name: "etc/passwd/"})}, false},
		"a file is where /etc was":         {[][]byte{has, entries(t, file("etc"))}, false},
		"the directory is only named":      {[][]byte{has, entries(t, tar.Header{Typeflag: tar.TypeDir, Name: "etc/"})}, true},
		"a relative link":                  {[][]byte{entries(t, link("etc/passwd", "../usr/lib/passwd")), entries(t, file("usr/lib/passwd"))}, true},
		"an absolute link":                 {[][]byte{layer(t, "", "etc/passwd", "x"), entries(t, link("etc/passwd", "/own"), file("own"))}, true},
		"a link to nothing":                {[][]byte{has, entries(t, link("etc/passwd", "/own"))}, false},
		"/etc is a link":                   {[][]byte{entries(t, link("etc", "usr/etc")), entries(t, file("usr/etc/passwd"))}, true},
		"a hard link is where /etc was":    {[][]byte{has, entries(t, tar.Header{Typeflag: tar.TypeLink, Name: "etc", Linkname: "one"}, file("one"))}, false},
		"a hard link":                      {[][]byte{entries(t, file("one"), tar.Header{Typeflag: tar.TypeLink, Name: "etc/passwd", Linkname: "one"}), layer(t, "", ".wh.one", "")}, true},
	} {
		if got, there, err := AccountOf(layout(t, c.layers...), "ada"); err != nil || there != c.there || there && got.Home != "/home/ada" {
			t.Errorf("%s: got %+v, %t, %v", what, got, there, err)
		}
	}
	if _, _, err := AccountOf(layout(t, entries(t, link("etc/passwd", "passwd"))), "ada"); err == nil || !strings.Contains(err.Error(), "a link that leads nowhere") {
		t.Errorf("a link to itself: %v", err)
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

// TestARegistryCannotGiveOtherBytesThanADigestNames: what a reference or an index names by a digest is that, whatever
// the registry says it answers.
func TestARegistryCannotGiveOtherBytesThanADigestNames(t *testing.T) {
	s := newServer(t)
	mine, theirs := s.image("", layer(t, "", "a", "mine")), s.image("", layer(t, "", "a", "theirs"))
	s.other = map[digest.Digest]digest.Digest{mine: theirs}
	for name, fetch := range map[string]func() error{
		"a reference": func() error {
			_, err := s.images(false, newStore(t)).Fetch(t.Context(), "example.org/"+repo+"@"+string(mine), amd64)
			return err
		},
		"a copy": func() error {
			return source{s, ociref.Reference{Repository: repo}}.copyTo(t.Context(), t.TempDir(), mine)
		},
	} {
		if err := fetch(); err == nil || !strings.Contains(err.Error(), "the registry answers "+string(theirs)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	index := v1.Index{MediaType: v1.MediaTypeImageIndex, Manifests: []v1.Descriptor{{MediaType: v1.MediaTypeImageManifest, Digest: "no-digest", Size: 1, Platform: &amd64}}}
	index.SchemaVersion = 2
	data, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (source{answers{s, data}, ociref.Reference{Repository: repo, Tag: "v1"}}).manifestFor(t.Context(), amd64); err == nil || !strings.Contains(err.Error(), `its index: "no-digest"`) {
		t.Errorf("an index without a digest: %v", err)
	}
	s.wrong = s.blob(v1.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`)).Digest
	if _, err := s.images(false, newStore(t)).Fetch(t.Context(), "example.org/"+repo+"@"+string(theirs), amd64); err == nil || !strings.Contains(err.Error(), "the registry answers sha256:") {
		t.Errorf("another configuration: %v", err)
	}
}

// answers is a registry whose tag has these bytes as an index.
type answers struct {
	*server
	data []byte
}

func (a answers) GetTag(context.Context, string, string) (ociregistry.BlobReader, error) {
	return ocimem.NewBytesReader(a.data, ociregistry.Descriptor{MediaType: v1.MediaTypeImageIndex, Digest: digest.FromBytes(a.data), Size: int64(len(a.data))}), nil
}

// TestAFileOfAccountsHasALimit: a layer is what somebody else made.
func TestAFileOfAccountsHasALimit(t *testing.T) {
	if _, _, err := AccountOf(layout(t, layer(t, "gzip", "etc/passwd", strings.Repeat("x", maxAccounts+1))), "ada"); err == nil || !strings.Contains(err.Error(), "has more than 1048576 bytes") {
		t.Errorf("got %v", err)
	}
}
