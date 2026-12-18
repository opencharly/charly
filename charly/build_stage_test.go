package main

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// buildOwner is a kind owner whose `build` row answers with a fixed reply (or error) and records
// the operation it was sent.
type buildOwner struct {
	reply []byte
	err   error
	got   *Operation
}

func (b *buildOwner) Reserved() string     { return "candy" }
func (b *buildOwner) Class() ProviderClass { return ClassKind }
func (b *buildOwner) Invoke(_ context.Context, op *Operation) (*Result, error) {
	b.got = op
	if b.err != nil {
		return nil, b.err
	}
	return &Result{JSON: b.reply}, nil
}

func blobDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// stageImage ingests a one-layer OCI image into the image store under ref and returns the digest
// of the stored index: the artifact digest a kind's Build reply names.
func stageImage(t *testing.T, ref string) string {
	t.Helper()
	layer := []byte("layer of " + ref)
	config := []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":["` + blobDigest(layer) + `"]}}`)
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config":        map[string]any{"mediaType": "application/vnd.oci.image.config.v1+json", "digest": blobDigest(config), "size": len(config)},
		"layers":        []any{map[string]any{"mediaType": "application/vnd.oci.image.layer.v1.tar", "digest": blobDigest(layer), "size": len(layer)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	index, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.index.v1+json",
		"manifests": []any{map[string]any{
			"mediaType":   "application/vnd.oci.image.manifest.v1+json",
			"digest":      blobDigest(manifest),
			"size":        len(manifest),
			"annotations": map[string]string{storekit.AnnotationImageName: ref},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "image.tar")
	f, err := os.Create(path) // #nosec G304 — a path this test chose.
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	members := []struct {
		name string
		data []byte
	}{
		{"oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)},
		{"index.json", index},
		{"blobs/sha256/" + strings.TrimPrefix(blobDigest(manifest), "sha256:"), manifest},
		{"blobs/sha256/" + strings.TrimPrefix(blobDigest(config), "sha256:"), config},
		{"blobs/sha256/" + strings.TrimPrefix(blobDigest(layer), "sha256:"), layer},
	}
	for _, m := range members {
		if err := tw.WriteHeader(&tar.Header{Name: m.name, Mode: 0o644, Size: int64(len(m.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	img, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := img.Add(path, ref)
	if err != nil {
		t.Fatalf("stage image: %v", err)
	}
	return digest
}

func replyFor(t *testing.T, form, digest string) []byte {
	t.Helper()
	raw, err := json.Marshal(spec.BuildOutput{Artifact: spec.WireArtifactRef{Form: form, Digest: spec.Digest(digest)}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestRunBuildStage covers the driver's Build step end to end over a real image store: the owner
// is sent the complete input under its identity, the artifact is published only after a good
// reply, and every failure returns no artifact and leaves the ref unpublished.
func TestRunBuildStage(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	in := spec.BuildInput{Identity: "box-app", Form: "image"}
	ref := "example.invalid/app:build"
	staged := stageImage(t, "example.invalid/app:staged")
	img, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	published := func() bool {
		t.Helper()
		ok, err := img.Has(ref)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	t.Run("owner failure publishes nothing", func(t *testing.T) {
		owner := &buildOwner{err: errors.New("owner refused")}
		if _, err := runBuildStage(context.Background(), owner, in, ref); err == nil || !strings.Contains(err.Error(), "owner refused") {
			t.Fatalf("err = %v, want the owner's error", err)
		}
		if published() {
			t.Fatal("a failed owner call published the ref")
		}
	})
	t.Run("a form other than the one asked for is refused", func(t *testing.T) {
		owner := &buildOwner{reply: replyFor(t, "disk", staged)}
		if _, err := runBuildStage(context.Background(), owner, in, ref); err == nil || !strings.Contains(err.Error(), `form "disk"`) {
			t.Fatalf("err = %v, want a form mismatch", err)
		}
		if published() {
			t.Fatal("a mismatched form published the ref")
		}
	})
	t.Run("a digest whose graph is missing from the store publishes nothing", func(t *testing.T) {
		owner := &buildOwner{reply: replyFor(t, "image", "sha256:"+strings.Repeat("a", 64))}
		if _, err := runBuildStage(context.Background(), owner, in, ref); err == nil {
			t.Fatal("a digest with no content in the store was published")
		}
		if published() {
			t.Fatal("an unreachable digest published the ref")
		}
	})
	t.Run("a cancelled call publishes nothing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		owner := &buildOwner{reply: replyFor(t, "image", staged)}
		if _, err := runBuildStage(ctx, owner, in, ref); err == nil {
			t.Fatal("a cancelled call returned an artifact")
		}
		if published() {
			t.Fatal("a cancelled call published the ref")
		}
	})
	t.Run("a good reply is published and returned", func(t *testing.T) {
		owner := &buildOwner{reply: replyFor(t, "image", staged)}
		out, err := runBuildStage(context.Background(), owner, in, ref)
		if err != nil {
			t.Fatalf("runBuildStage: %v", err)
		}
		if string(out.Artifact.Digest) != staged {
			t.Fatalf("artifact digest = %q, want %q", out.Artifact.Digest, staged)
		}
		if owner.got == nil || owner.got.Op != opBuild || owner.got.Identity != "box-app" {
			t.Fatalf("the owner was sent %+v, want the build row for box-app", owner.got)
		}
		var sent spec.BuildInput
		if err := json.Unmarshal(owner.got.Params, &sent); err != nil || sent.Form != "image" || sent.Identity != "box-app" {
			t.Fatalf("the owner's input = %+v (%v), want the complete BuildInput", sent, err)
		}
		if got, ok, err := img.Lookup(ref); err != nil || !ok || got != staged {
			t.Fatalf("Lookup(%s) = %q %v %v, want the staged digest", ref, got, ok, err)
		}
	})
}
