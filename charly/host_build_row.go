package main

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"go.yaml.in/yaml/v4"

	"github.com/opencharly/charly/charly/internal/registry"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

const formImage = "image"

// hostBuildRow answers a plugin's request to build a box (D-ROLE-7): it derives the start artifact and the IR from the
// load and has the plugin of the box's kind make the artifact (D-FORM-2).
func hostBuildRow(ctx context.Context, call hostCoreCall, payload []byte) ([]byte, error) {
	var asked spec.BuildRequest
	if err := json.Unmarshal(payload, &asked); err != nil {
		return nil, callerror.Errorf("invalid", "build: %s", err)
	}
	if whileResolving(call.Context) || len(loadsInValidation(call.Context)) > 0 {
		return nil, callerror.Errorf("unmet", "build: the project is not validated yet, and a box is built after that")
	}
	if call.found.n.kind() != "box" {
		return nil, callerror.Errorf("unmet", "build: %s has no `from:`, so it is no box", asked.Identity)
	}
	if asked.Form != formImage {
		return nil, callerror.Errorf("unavailable", "build: core builds no %s yet", asked.Form)
	}
	ctx, end := call.within(ctx)
	defer end()
	store, err := storekit.Open()
	if err != nil {
		return nil, callerror.Errorf("unavailable", "build: %s", err)
	}
	made, err := call.found.load.imageOf(ctx, store, call.found.n)
	if err != nil {
		return nil, fmt.Errorf("build of %s: %w", asked.Identity, err)
	}
	return json.Marshal(spec.BuildOutput{Artifact: made})
}

// imageOf is the image of a source or a box. The one of a box is built when the store has none of its inputs.
func (p *loadedProject) imageOf(ctx context.Context, store *storekit.Store, n *linkedNode) (spec.WireArtifactRef, error) {
	none := spec.WireArtifactRef{}
	switch n.kind() {
	case "source":
		return p.fetched(ctx, store, n)
	case "box":
	default:
		return none, callerror.Errorf("unavailable", "%s is a %s, and core keeps no capture of one yet", n.Identity, n.kind())
	}
	if of := field(n.Resolved, "platform"); of != nil && !writes(of, runtime.GOARCH) {
		return none, callerror.Errorf("unavailable", "%s: %s is not for %s, the platform of this host", n.at(), n.Identity, runtime.GOARCH)
	}
	start, err := p.imageOf(ctx, store, p.refersTo(n, "from"))
	if err != nil {
		return none, err
	}
	dir, there, err := artifactIn(store, start.Digest)
	if err != nil {
		return none, err
	}
	if !there {
		return none, callerror.Errorf("not_found", "the start image %s of %s has left the store", start.Digest, n.Identity)
	}
	actions, err := p.irOf(ctx, n, store, dir)
	if err != nil {
		return none, err
	}
	in := spec.BuildInput{Identity: p.refs[n], Start: start, Ir: actions, Form: formImage}
	key, err := artifactKey(in)
	if err != nil {
		return none, err
	}
	made := spec.WireArtifactRef{Form: formImage, Digest: key}
	if _, there, err := artifactIn(store, key); err != nil || there {
		return made, err
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return none, err
	}
	prov, err := providerIn(ctx, n.Plugin, ClassKind, string(n.word()))
	if err != nil {
		return none, err
	}
	reply, err := callMaking(ctx, prov, opBuild, in.Identity, payload, key)
	if err != nil {
		return none, err
	}
	var out spec.BuildOutput
	if err := json.Unmarshal(reply, &out); err != nil {
		return none, err
	}
	if out.Artifact != made {
		return none, callerror.Errorf("internal", "plugin %s answers the %s %s, and not the one core asked it to make", n.Plugin.Key, out.Artifact.Form, out.Artifact.Digest)
	}
	if _, there, err = artifactIn(store, key); err == nil && !there {
		err = callerror.Errorf("internal", "plugin %s answers an artifact it did not put into the store", n.Plugin.Key)
	}
	return made, err
}

// artifactKey is the digest of the inputs of a build: its start artifact, its IR and its form (D-FORM-2).
func artifactKey(in spec.BuildInput) (spec.Digest, error) {
	data, err := json.Marshal([]any{in.Start.Digest, in.Ir, in.Form})
	return spec.Digest(contentDigest(data)), err
}

// fetched is the image of a source for the platform of this host.
func (p *loadedProject) fetched(ctx context.Context, store *storekit.Store, source *linkedNode) (spec.WireArtifactRef, error) {
	oci := field(source.Resolved, "oci")
	if oci == nil {
		return spec.WireArtifactRef{}, callerror.Errorf("unavailable", "%s: core starts a box from no other origin than `oci` yet", source.at())
	}
	images := registry.Images{Store: store, Refresh: refreshTags, Registry: registryAt}
	key, err := images.Fetch(ctx, oci.Value, v1.Platform{OS: "linux", Architecture: runtime.GOARCH})
	return spec.WireArtifactRef{Form: formImage, Digest: spec.Digest(key)}, err
}

// registryAt is the registry at a host. A test has its own.
var registryAt = registry.Anonymous

// writes says whether a value of a document has a word.
func writes(n *yaml.Node, word string) bool {
	for scalar := range scalars(n) {
		if scalar.Value == word {
			return true
		}
	}
	return false
}
