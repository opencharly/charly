// Package registry fetches an image of a registry into the content store, and reads what a box needs to know of one.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/opencharly/charly/charly/internal/resolved"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
)

const (
	mediaTypeDigest = "application/vnd.opencharly.digest.v1"
	dockerList      = "application/vnd.docker.distribution.manifest.list.v2+json"
	dockerManifest  = "application/vnd.docker.distribution.manifest.v2+json"
	// maxManifest is more than any manifest or index has.
	maxManifest = 8 << 20
)

// Images are the images of registries.
type Images struct {
	Store   *storekit.Store
	Refresh bool // asks again what a tag is (D-STORE-5)
	// Registry is the registry at a host, for one repository of it.
	Registry func(host, repository string) (ociregistry.Interface, error)
}

// Fetch has the image of a reference in the store, for one platform, and answers the digest it was fetched by, which is
// its key (D-PROTO-22).
func (i Images) Fetch(ctx context.Context, name string, platform v1.Platform) (string, error) {
	ref, err := ociref.Parse(name)
	if err != nil {
		return "", callerror.Errorf("invalid", "%s", err)
	}
	if ref.Tag == "" {
		ref.Tag = "latest"
	}
	registry, err := i.Registry(ref.Host, ref.Repository)
	if err != nil {
		return "", callerror.Errorf("unavailable", "%s: %s", name, err)
	}
	from := source{registry, ref}
	tags := resolved.Tags{Store: i.Store, Refresh: i.Refresh, Of: "registry", MediaType: mediaTypeDigest}
	tag := ref.Tag
	if ref.Digest != "" { // it says which one
		tag = ""
	}
	key, err := tags.Get(ctx, name+" "+platformName(platform), tag, func(ctx context.Context) (string, error) {
		return from.manifestFor(ctx, platform)
	})
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if _, there, err := i.Store.LookupEntry(key); err != nil || there {
		return key, err
	}
	if err := i.put(ctx, from, digest.Digest(key)); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return key, nil
}

func platformName(p v1.Platform) string {
	return strings.TrimSuffix(p.OS+"/"+p.Architecture+"/"+p.Variant, "/")
}

// put copies an image into a directory on the disk of the store, and that into the store, which checks each blob.
func (i Images) put(ctx context.Context, from source, manifest digest.Digest) (err error) {
	if err := i.Store.EnsureLayout(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(i.Store.Dir()), "fetch-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := from.copyTo(ctx, dir, manifest); err != nil {
		return err
	}
	return i.Store.PutArtifact(string(manifest), dir)
}

type source struct {
	ociregistry.Interface
	ref ociref.Reference
}

// manifestFor is the digest of the manifest for a platform.
func (s source) manifestFor(ctx context.Context, platform v1.Platform) (string, error) {
	var from ociregistry.BlobReader
	var err error
	if s.ref.Digest != "" {
		from, err = s.GetManifest(ctx, s.ref.Repository, s.ref.Digest)
	} else {
		from, err = s.GetTag(ctx, s.ref.Repository, s.ref.Tag)
	}
	if err != nil {
		return "", unavailable(err)
	}
	data, of, err := read(from)
	if err == nil && s.ref.Digest != "" {
		err = verified(data, s.ref.Digest)
	}
	if err != nil {
		return "", err
	}
	if of.MediaType != v1.MediaTypeImageIndex && of.MediaType != dockerList {
		return string(digest.FromBytes(data)), s.isFor(ctx, data, platform)
	}
	var index v1.Index
	if err := json.Unmarshal(data, &index); err != nil {
		return "", callerror.Errorf("invalid", "its index: %s", err)
	}
	var has []string
	for _, one := range index.Manifests {
		if one.Platform == nil {
			continue
		}
		if isPlatform(*one.Platform, platform) {
			if err := one.Digest.Validate(); err != nil {
				return "", callerror.Errorf("invalid", "its index: %q: %s", one.Digest, err)
			}
			return string(one.Digest), nil
		}
		has = append(has, platformName(*one.Platform))
	}
	return "", callerror.Errorf("invalid", "it has no image for %s, only for %s", platformName(platform), strings.Join(has, ", "))
}

// isFor says whether the one image of a reference is for a platform. Its configuration says for which it is.
func (s source) isFor(ctx context.Context, manifest []byte, platform v1.Platform) error {
	var of v1.Manifest
	if err := json.Unmarshal(manifest, &of); err != nil {
		return callerror.Errorf("invalid", "its manifest: %s", err)
	}
	from, err := s.GetBlob(ctx, s.ref.Repository, of.Config.Digest)
	if err != nil {
		return unavailable(err)
	}
	data, _, err := read(from)
	if err == nil {
		err = verified(data, of.Config.Digest)
	}
	if err != nil {
		return err
	}
	var is v1.Platform
	if err := json.Unmarshal(data, &is); err != nil {
		return callerror.Errorf("invalid", "its configuration: %s", err)
	}
	if !isPlatform(is, platform) {
		return callerror.Errorf("invalid", "it is an image for %s, and not for %s", platformName(is), platformName(platform))
	}
	return nil
}

func isPlatform(has, want v1.Platform) bool {
	return has.OS == want.OS && has.Architecture == want.Architecture && (want.Variant == "" || has.Variant == want.Variant)
}

// layerType is the type OCI gives a layer that has one of Docker.
var layerType = map[string]string{
	"application/vnd.docker.image.rootfs.diff.tar":      v1.MediaTypeImageLayer,
	"application/vnd.docker.image.rootfs.diff.tar.gzip": v1.MediaTypeImageLayerGzip,
	"application/vnd.docker.image.rootfs.diff.tar.zstd": v1.MediaTypeImageLayerZstd,
	v1.MediaTypeImageLayer:                              v1.MediaTypeImageLayer,
	v1.MediaTypeImageLayerGzip:                          v1.MediaTypeImageLayerGzip,
	v1.MediaTypeImageLayerZstd:                          v1.MediaTypeImageLayerZstd,
}

// copyTo writes the image into dir, as the one image of an OCI Image Layout.
func (s source) copyTo(ctx context.Context, dir string, at digest.Digest) error {
	from, err := s.GetManifest(ctx, s.ref.Repository, at)
	if err != nil {
		return unavailable(err)
	}
	data, of, err := read(from)
	if err == nil {
		err = verified(data, at)
	}
	if err != nil {
		return err
	}
	var manifest v1.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return callerror.Errorf("invalid", "its manifest: %s", err)
	}
	if err := storekit.OpenStoreDir(dir).EnsureLayout(); err != nil {
		return err
	}
	if of.MediaType == dockerManifest { // the store keeps the OCI form (D-STORE-3), which names the same blobs by other types
		manifest.MediaType = v1.MediaTypeImageManifest
		manifest.Config.MediaType = v1.MediaTypeImageConfig
		for i := range manifest.Layers {
			known, ok := layerType[manifest.Layers[i].MediaType]
			if !ok {
				return callerror.Errorf("invalid", "its layer %s is a %s, which no image of OCI has", manifest.Layers[i].Digest, manifest.Layers[i].MediaType)
			}
			manifest.Layers[i].MediaType = known
		}
		if data, err = json.Marshal(manifest); err != nil {
			return err
		}
		of.MediaType, at = v1.MediaTypeImageManifest, digest.FromBytes(data)
	}
	if err := write(dir, at, strings.NewReader(string(data)), int64(len(data))); err != nil {
		return err
	}
	done := map[digest.Digest]bool{}
	for _, one := range append([]v1.Descriptor{manifest.Config}, manifest.Layers...) {
		if done[one.Digest] {
			continue
		}
		done[one.Digest] = true
		blob, err := s.GetBlob(ctx, s.ref.Repository, one.Digest)
		if err != nil {
			return unavailable(err)
		}
		if err := errors.Join(write(dir, one.Digest, blob, one.Size), blob.Close()); err != nil {
			return err
		}
	}
	index, err := json.Marshal(v1.Index{
		Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageIndex,
		Manifests: []v1.Descriptor{{MediaType: of.MediaType, Digest: at, Size: int64(len(data))}},
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, v1.ImageIndexFile), index, 0o600)
}

// unavailable is the error of a registry.
func unavailable(err error) error { return callerror.Errorf("unavailable", "%s", err) }

func read(from ociregistry.BlobReader) ([]byte, ociregistry.Descriptor, error) {
	data, err := io.ReadAll(io.LimitReader(from, maxManifest+1))
	if err = errors.Join(err, from.Close()); err != nil {
		return nil, from.Descriptor(), unavailable(err)
	}
	if len(data) > maxManifest {
		return nil, from.Descriptor(), callerror.Errorf("invalid", "its manifest has more than %d bytes", maxManifest)
	}
	return data, from.Descriptor(), nil
}

// verified says that what a registry answers is what a digest names. A client checks it against what the registry says
// of it, which is not the same.
func verified(data []byte, want digest.Digest) error {
	if err := want.Validate(); err != nil {
		return callerror.Errorf("invalid", "%q: %s", want, err)
	}
	if got := want.Algorithm().FromBytes(data); got != want {
		return callerror.Errorf("invalid", "the registry answers %s for %s", got, want)
	}
	return nil
}

// write writes a blob of a directory. It takes no more than the manifest says the blob has.
func write(dir string, name digest.Digest, from io.Reader, size int64) error {
	if err := name.Validate(); err != nil {
		return callerror.Errorf("invalid", "%s", err)
	}
	at := blob(dir, name)
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(file, io.LimitReader(from, size+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return unavailable(err)
	}
	if n != size {
		return callerror.Errorf("unavailable", "%s has %d bytes or more, and not %d", name, n, size)
	}
	return nil
}

func blob(dir string, name digest.Digest) string {
	return filepath.Join(dir, v1.ImageBlobsDir, name.Algorithm().String(), name.Encoded())
}
