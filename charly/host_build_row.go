package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"go.yaml.in/yaml/v4"

	"github.com/opencharly/charly/charly/internal/ir"
	"github.com/opencharly/charly/charly/internal/registry"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

const formImage = "image"

// hostBuildRow answers a plugin's request to build a box (D-ROLE-10): it derives the start artifact and the IR from the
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
		return nil, err
	}
	return json.Marshal(spec.BuildOutput{Artifact: made})
}

// imageOf is the image of a source or a box. The one of a box is built when the store has none of its inputs.
func (p *loadedProject) imageOf(ctx context.Context, store *storekit.Store, n *linkedNode) (spec.WireArtifactRef, error) {
	none := spec.WireArtifactRef{}
	// A `from:` names a box, a deployment or what a box starts from in the end (S9).
	if n.deployment() {
		return none, callerror.Errorf("unavailable", "%s is a %s, and core keeps no capture of one yet", n.Identity, n.kind())
	}
	if n.kind() != "box" {
		image, err := p.fetched(ctx, store, n)
		return image, p.whole(n, err)
	}
	if of := field(n.Resolved, "platform"); of != nil && !hasWord(of, runtime.GOARCH) {
		return none, callerror.Errorf("unavailable", "%s: %s is not for %s, the platform of this host", n.at(), n.Identity, runtime.GOARCH)
	}
	start, err := p.imageOf(ctx, store, p.refersTo(n, "from"))
	if err != nil {
		return none, err
	}
	dir, err := heldArtifact(store, start.Digest)
	if err != nil {
		return none, p.whole(n, err)
	}
	in, err := p.buildInput(ctx, n, store, start, dir)
	if err != nil {
		return none, p.whole(n, err)
	}
	key, err := artifactKey(in)
	if err != nil {
		return none, err
	}
	made := spec.WireArtifactRef{Form: formImage, Digest: key}
	if _, built, err := artifactIn(store, key); err != nil || built {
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
	holding, discard, err := holdingDir()
	if err != nil {
		return none, err
	}
	defer discard() // what a call that failed put is nobody's
	reply, err := callMaking(ctx, prov, opBuild, in.Identity, payload, key, holding)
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
	return made, p.whole(n, keepArtifact(store, holding, key))
}

// holdingDir is a new directory below the cache root for what one call makes, and what removes it.
func holdingDir() (string, func(), error) {
	cache, err := storeroot.Dir(storeroot.RootCache)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(cache, "build-*")
	return dir, func() {
		// A view of the store has directories nobody can write in, its owner too until it says otherwise.
		_ = filepath.WalkDir(dir, func(at string, of fs.DirEntry, err error) error {
			if err == nil && of.IsDir() {
				_ = os.Chmod(at, 0o700)
			}
			return nil
		})
		_ = os.RemoveAll(dir)
	}, err
}

// whole is an error of core about a node as one #Error with all its text. A call ends with the innermost #Error only, as
// core received it (D-PROTO-7), so what core itself says around one, or beside it, belongs in the message.
func (p *loadedProject) whole(n *linkedNode, err error) error {
	if err == nil {
		return nil
	}
	code, text := "internal", err.Error()
	if said, ok := errors.AsType[*callerror.Error](err); ok {
		code, text = said.Said.Code, strings.Replace(text, said.Error(), string(said.Said.Message), 1)
	}
	return &callerror.Error{Said: spec.Error{Code: code, Message: spec.Text(text), Identity: p.refs[n]}}
}

// buildInput is everything the image of a box is made of (D-FORM-2). Its start artifact stands in the directory dir.
func (p *loadedProject) buildInput(ctx context.Context, box *linkedNode, store *storekit.Store, start spec.WireArtifactRef, dir string) (spec.BuildInput, error) {
	in := spec.BuildInput{Identity: p.refs[box], Start: start, Form: formImage}
	stack, err := p.stackFor(ctx, box, store, dir)
	if err != nil {
		return in, err
	}
	if check := stack.Check(); check != "" {
		return in, callerror.Errorf("unavailable", "the check %q runs on the box's artifact, which is the box's only once it passed (D-PROTO-29, D-CHK-5), and core cannot run a check yet", check)
	}
	if in.Ir, err = ir.Compile(stack); err != nil {
		return in, err
	}
	if in.Label, err = p.labelsOf(ctx, box, stack); err != nil {
		return in, err
	}
	system := p.systemOf(box)
	os, err := system.body()
	if err != nil {
		return in, err
	}
	init, err := p.targets[field(field(system.Resolved, "init"), osInitFor[formImage])].body()
	if err != nil {
		return in, err
	}
	in.Os, in.Init = os.Value, init.Value
	if of := field(box.Resolved, "entrypoint"); of != nil {
		for one := range scalars(of) {
			in.Entrypoint = append(in.Entrypoint, spec.Text(one.Value))
		}
	}
	return in, nil
}

// osInitFor is the field of an `os` that names its init for a form.
var osInitFor = map[string]string{formImage: "container"}

// artifactKey is the digest of the input of a build, which holds everything the artifact is made of (D-FORM-2).
func artifactKey(in spec.BuildInput) (spec.Digest, error) {
	data, err := json.Marshal(in)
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
var registryAt = registry.At

// hasWord says whether a value of a document has a word.
func hasWord(n *yaml.Node, word string) bool {
	for scalar := range scalars(n) {
		if scalar.Value == word {
			return true
		}
	}
	return false
}
