package main

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestPublishBuiltArtifactRejects covers the Build-publication guards: a reply with no digest, a
// non-image form and a cancelled context all fail loudly and never publish.
func TestPublishBuiltArtifactRejects(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	if _, err := publishBuiltArtifact(context.Background(), spec.BuildOutput{}, "ref"); err == nil || !strings.Contains(err.Error(), "no artifact digest") {
		t.Errorf("missing digest: err = %v, want no artifact digest", err)
	}
	if _, err := publishBuiltArtifact(context.Background(), spec.BuildOutput{Artifact: spec.WireArtifactRef{Form: "disk", Digest: "sha256:abc"}}, "ref"); err == nil || !strings.Contains(err.Error(), "no OCI image entry") {
		t.Errorf("disk form: err = %v, want no OCI image entry", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := spec.BuildOutput{Artifact: spec.WireArtifactRef{Form: "image", Digest: spec.Digest("sha256:" + strings.Repeat("0", 64))}}
	if _, err := publishBuiltArtifact(ctx, out, "ref"); err == nil {
		t.Errorf("cancelled publication must fail, got nil")
	}
}
