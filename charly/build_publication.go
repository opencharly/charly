package main

import (
	"context"
	"fmt"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// publishBuiltArtifact records a built image under ref in the image store of the host (D-STORE-3, D-STORE-7).
// The digest of the entry equals the one of the artifact, and every blob it names is in the store. Otherwise it
// returns an error and leaves ref unchanged. Only its tests call it.
func publishBuiltArtifact(ctx context.Context, out spec.BuildOutput, ref string) error {
	digest := string(out.Artifact.Digest)
	if digest == "" {
		return fmt.Errorf("build publication: the Build reply carries no artifact digest")
	}
	if out.Artifact.Form != "image" {
		return fmt.Errorf("build publication: artifact form %q has no OCI image entry to publish (only the image form is published here)", out.Artifact.Form)
	}
	img, err := storekit.OpenImageStore()
	if err != nil {
		return fmt.Errorf("build publication: open image store: %w", err)
	}
	published, err := img.PublishIndex(ctx, digest, ref)
	if err != nil {
		return fmt.Errorf("build publication: %w", err)
	}
	if published != digest {
		return fmt.Errorf("build publication: store recorded %q for artifact digest %q", published, digest)
	}
	return nil
}
