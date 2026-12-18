package main

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

func TestBuildStagePreservesPublishedRefOnFailedReplacement(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	const ref = "example.invalid/app:build"
	original := stageImage(t, ref)
	img, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	in := spec.BuildInput{Identity: "box-app", Form: "image"}

	t.Run("missing replacement graph", func(t *testing.T) {
		out, err := runBuildStage(context.Background(), &buildOwner{reply: replyFor(t, "image", "sha256:"+strings.Repeat("a", 64))}, in, ref)
		if err == nil || out.Artifact.Digest != "" {
			t.Fatalf("want failure and no receipt; got %+v, %v", out, err)
		}
		got, ok, err := img.Lookup(ref)
		if err != nil || !ok || got != original {
			t.Fatalf("existing ref changed: %q, %t, %v; want %q", got, ok, err, original)
		}
	})

	t.Run("cancelled replacement", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out, err := runBuildStage(ctx, &buildOwner{reply: replyFor(t, "image", original)}, in, ref)
		if err == nil || out.Artifact.Digest != "" {
			t.Fatalf("want failure and no receipt; got %+v, %v", out, err)
		}
		got, ok, err := img.Lookup(ref)
		if err != nil || !ok || got != original {
			t.Fatalf("existing ref changed: %q, %t, %v; want %q", got, ok, err, original)
		}
	})
}
