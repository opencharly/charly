package main

import (
	"context"
	"fmt"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// build_publication.go — the publication step of core's Build stage driver (design-cue, charly#1362;
// DESIGN D-STORE-3, D-STORE-7). A kind's Build handler puts the artifact's content blobs through
// the host `put content` row and returns #BuildOutput{artifact: {form, digest}}. Before that
// receipt is usable by any consumer, the stage driver records the reachable OCI image entry over
// the host's image store with StoreKit's PublishIndex (the same index lock protocol the cleaner
// uses): the entry's digest equals the returned artifact digest and every referenced blob must
// already be in the store. A failed or cancelled publication returns an error and no artifact — the
// previous ref stays unchanged (D-LAW-5: no bare digest ever reaches a consumer as a receipt).

// publishBuiltArtifact records the reachable image entry for a Build reply on ref and returns the
// published digest (equal to the artifact digest).
func publishBuiltArtifact(ctx context.Context, out spec.BuildOutput, ref string) (string, error) {
	digest := string(out.Artifact.Digest)
	if digest == "" {
		return "", fmt.Errorf("build publication: the Build reply carries no artifact digest")
	}
	if out.Artifact.Form != "image" {
		return "", fmt.Errorf("build publication: artifact form %q has no OCI image entry to publish (only the image form is published here)", out.Artifact.Form)
	}
	img, err := storekit.OpenImageStore()
	if err != nil {
		return "", fmt.Errorf("build publication: open image store: %w", err)
	}
	published, err := img.PublishIndex(ctx, digest, ref)
	if err != nil {
		return "", fmt.Errorf("build publication: %w", err)
	}
	if published != digest {
		return "", fmt.Errorf("build publication: store recorded %q for artifact digest %q", published, digest)
	}
	return published, nil
}
