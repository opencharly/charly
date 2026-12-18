package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/spec"
)

// build_stage.go — the Build step of core's stage driver (DESIGN §14.3: the stage driver runs a
// kind's methods; D-ROLE-7: a plugin's request for a kind method is run by it). It sends the kind
// owner's `build` row a complete #BuildInput and, only after the owner replies, publishes the
// reachable image entry (build_publication.go): no bare digest reaches a consumer as a receipt.

// runBuildStage calls owner's `build` row for identity with in and publishes the artifact it
// returns on ref. A reply whose artifact is not the form the call asked for, a failed call and a
// failed publication each return an error and no artifact.
func runBuildStage(ctx context.Context, owner Provider, in spec.BuildInput, ref string) (spec.BuildOutput, error) {
	params, err := json.Marshal(in)
	if err != nil {
		return spec.BuildOutput{}, fmt.Errorf("build stage: encode the build input: %w", err)
	}
	res, err := owner.Invoke(ctx, &Operation{Reserved: owner.Reserved(), Op: opBuild, Params: params, Identity: string(in.Identity)})
	if err != nil {
		return spec.BuildOutput{}, fmt.Errorf("build stage: %s: %w", in.Identity, err)
	}
	var out spec.BuildOutput
	if err := json.Unmarshal(res.JSON, &out); err != nil {
		return spec.BuildOutput{}, fmt.Errorf("build stage: decode the build reply of %s: %w", in.Identity, err)
	}
	if out.Artifact.Form != in.Form {
		return spec.BuildOutput{}, fmt.Errorf("build stage: %s returned an artifact of form %q, the call asked for %q", in.Identity, out.Artifact.Form, in.Form)
	}
	if err := publishBuiltArtifact(ctx, out, ref); err != nil {
		return spec.BuildOutput{}, err
	}
	return out, nil
}
