package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/charly/charly/internal/publication"
	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// hostChangeRow answers a plugin's request for one of the methods that change a deployment — `realize`,
// `transition`, `capture` and `restore` (D-ROLE-7). It judges the #CallerRequest by D-ROLE-7, refuses it while nodes are resolved or validated, derives the deployment from the
// load and runs its stages through charly/internal/stage with the receipt stageHost (D-ROLE-1, D-DEP-4, D-DRV-1).
// `realize` answers #RealizeOutput, `transition` #Done and `capture` #CaptureOutput; `restore` answers `unmet`
// naming the capture record core does not keep yet (opencharly/charly#1863, D-CAPTURE-5) and runs no stage.
func hostChangeRow(ctx context.Context, method, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error) {
	switch method {
	case opRealize, opTransition, opCapture, opRestore:
	default:
		return nil, callerror.Errorf("unavailable", "%s: core runs no stage for it", method)
	}
	call, err := authorizeHostRow(ctx, method, key, headerJSON, payload)
	if err != nil {
		return nil, err
	}
	var req struct {
		Identity spec.Ref `json:"identity"`
		To       string   `json:"to"`
		Capture  string   `json:"capture"`
		From     spec.Ref `json:"from"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, callerror.Errorf("invalid", "callerRequest.%s: %s", method, err)
	}
	if whileResolving(call.Context) {
		return nil, callerror.Errorf("unmet", "%s: a node is being resolved, and a deployment is changed after that", method)
	}
	if len(loadsInValidation(call.Context)) > 0 {
		return nil, callerror.Errorf("unmet", "%s: no deployment is changed while nodes are validated (D-ROLE-8)", method)
	}
	load, n := call.found.load, call.found.n
	ctx, end := call.within(ctx)
	defer end()
	d, err := call.deploymentFor(ctx, load, n)
	if err == nil && method == opRealize {
		d.Artifact, err = artifactFor(ctx, load, n)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", method, req.Identity, err)
	}
	cmd := &stage.Command{Host: newStageHost(ctx, call, load, n), Deployment: d}
	switch method {
	case opRealize:
		// Only a realization makes bindings: a deployment is stopped with those its state records (D-CAP-11).
		if err := load.capabilitiesOf(n, &cmd.Deployment); err != nil {
			return nil, err
		}
		out, _, err := cmd.Realize(ctx, send)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case opTransition:
		cmd.Deployment.Others = load.outside(n)
		if err := cmd.Transition(ctx, req.To); err != nil {
			return nil, err
		}
		return json.Marshal(spec.Done{})
	case opCapture:
		out, err := cmd.Capture(ctx, req.Capture, send)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	// opRestore: the caller's `from` names a capture of the deployment; core keeps no capture record or artifact yet
	// (opencharly/charly#1863), so the driver's #RestoreInput (its artifact and process) cannot be derived
	// (D-CAPTURE-5) and Command.Restore is not called.
	return nil, callerror.Errorf("unmet", "restore: the capture %q has no recorded artifact in core yet (opencharly/charly#1863)", req.From)
}

// deploymentFor is what core derives of the deployment node n from the load for the stage sequencer (D-ROLE-7): its
// kind key, identity, body and resolved references. artifactFor adds what a realization runs, stageHost.Place the
// parent's venue and what it mounts, and capabilitiesOf what it binds; no other method takes those. The load gives no
// IR yet — core has no producer for it.
func (c hostCoreCall) deploymentFor(ctx context.Context, load *loadedProject, n *linkedNode) (stage.Deployment, error) {
	in, err := c.nodeInput(ctx, load, n)
	if err != nil {
		return stage.Deployment{}, err
	}

	return stage.Deployment{
		Key:       spec.Key(string(ClassKind) + ":" + string(n.word())),
		Identity:  load.refs[n],
		Body:      in.Body,
		Reference: in.Reference,
	}, nil
}

// artifactFor is the artifact the deployment n runs, in the form the row of its driver declares (D-FORM-3). It is the
// first stage of a realization: a box the store has no artifact of is built. The row of a cluster's driver declares no
// form, because its workloads run the image form. It is empty for a deployment made from no box or source.
func artifactFor(ctx context.Context, load *loadedProject, n *linkedNode) (spec.WireArtifactRef, error) {
	none, from := spec.WireArtifactRef{}, load.runs(n)
	if from == nil {
		return none, nil
	}
	records, subsystem := load.drivenBy(n)
	driver, err := driverWord(ctx, subsystem, records) // the recorded one, else the one the host selects (D-DRV-1)
	if err != nil {
		return none, err
	}
	if forms := n.Project.kinds.driverForms[driver]; len(forms) > 0 && !slices.Contains(forms, formImage) {
		return none, callerror.Errorf("unavailable", "the driver %s runs a %s, and core builds none yet", driver, strings.Join(forms, " or a "))
	}
	store, err := storekit.Open()
	if err != nil {
		return none, callerror.Errorf("unavailable", "%s", err)
	}
	return load.imageOf(ctx, store, from.To)
}

// mountedFor is the volume behind each mount of the deployment n, which runs inside runs: the node its `name` references,
// or the implicit inner volume of the mount (D-VOL-2), each with its references and the image it starts as (D-DEF-3,
// D-VOL-7). A deployment written inside another is given the directory where that one mounts the same volume. Any other
// volume has to be realized where the deployment runs, see isIn; else the mount is refused (D-VOL-8).
func (c hostCoreCall) mountedFor(ctx context.Context, load *loadedProject, n, runs *linkedNode, d stage.Deployment) ([]stage.Mounted, error) {
	mounts, _ := d.Body["mount"].(map[string]any)
	if len(mounts) == 0 {
		return nil, nil
	}
	out := make([]stage.Mounted, 0, len(mounts))
	for _, key := range slices.Sorted(maps.Keys(mounts)) {
		mount, _ := mounts[key].(map[string]any)
		name, named := mount["name"].(string)
		of, volume, err := c.volumeNode(load, n, key, name, named)
		if err != nil {
			return nil, err
		}
		in, err := of.nodeInput(ctx, volume)
		if err != nil {
			return nil, err
		}
		m := stage.Mounted{
			Mount: spec.Name(key), Identity: in.Identity, Body: in.Body, Inner: volume.Parent == n, // written in it, or the implicit one (D-VOL-5)
			Reference: in.Reference, At: publication.Where(in.Identity, load.refs[runs]),
		}
		var path string
		if runs != nil {
			path = c.mountedAt(load, runs, volume)
		}
		at, err := of.isIn(volume)
		if err != nil {
			return nil, err
		}
		if path != "" {
			m.Place = &spec.VolumePlace{Directory: spec.Directory(path)}
		} else if at != runs {
			return nil, callerror.Errorf("unmet", "%s runs %s and cannot mount the volume %s, which is realized %s; a deployment mounts a volume realized where it runs, or one that the deployment it is written in mounts (D-VOL-8)",
				load.refs[n], load.place(runs), in.Identity, load.place(at))
		}
		if m.Place == nil {
			if m.Artifact, err = artifactFor(ctx, of, volume); err != nil {
				return nil, err
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// volumeNode is the node of the mount key of the deployment n, and the load it is in: the one its `name` references,
// else the implicit inner volume the load made for it (D-VOL-2). A name that is no node of the project is looked up in
// the call (D-ROLE-9), for `deploy add` writes the top-level volume of that name into the local document (D-DOC-4).
// Until it is written there is nothing to realize.
func (c hostCoreCall) volumeNode(load *loadedProject, n *linkedNode, key, name string, named bool) (*loadedProject, *linkedNode, error) {
	if !named {
		return load, load.named[spec.Ref(string(load.refs[n])+"."+key)], nil
	}
	if at := slices.IndexFunc(n.Refs, func(r nodeReference) bool { return r.Name == name }); at >= 0 {
		return load, n.Refs[at].To, nil
	}
	of, volume, err := c.node("mount", spec.Ref(name))
	switch {
	case err != nil:
		return nil, nil, err
	case volume == nil:
		return nil, nil, callerror.Errorf("unmet", "%s: the mount %s names the volume %q, which no node is yet; `charly deploy add` writes it (D-DOC-4)", load.refs[n], key, name)
	case volume.kind() != "volume":
		return nil, nil, callerror.Errorf("unmet", "%s: the mount %s names the volume %q, which is of the kind %s (D-VOL-2)", load.refs[n], key, name, volume.kind())
	}
	return of, volume, nil
}

// place says where what runs in the deployment around it runs, the host for none.
func (p *loadedProject) place(around *linkedNode) string {
	if around == nil {
		return "on the host"
	}
	return "in " + string(p.refs[around])
}

// around is the deployment n is written inside, nil when n is its own root and for no node. A node written beside is its
// own root (D-NEST-5), so only what is written inside counts.
func (n *linkedNode) around() *linkedNode {
	for m := n; m != nil && m.Parent != nil; m = m.Parent {
		if !m.IsBeside && m.Parent.deployment() {
			return m.Parent
		}
	}
	return nil
}

// runsIn is the deployment that n runs inside, nil when it runs in none and for no node. A deployment stays where a driver
// realized it, or a volume of its own, until both are absent, wherever a document has it by then (D-DRV-1, D-VOL-8). Before
// that, and where the state does not know the place, it is the one n is written inside. The identity of n names each
// deployment that it may be inside of, so the load has them.
func (p *loadedProject) runsIn(n *linkedNode) (around *linkedNode, err error) {
	if n == nil {
		return nil, nil
	}
	around, known, err := p.stays(n)
	if err != nil || known {
		return around, err
	}
	return n.around(), nil
}

// isIn is the deployment that a volume is in, nil for the host. It stays where its driver realized it until it is absent.
// Before that it is where the deployment runs that it is written in (D-VOL-8).
func (p *loadedProject) isIn(volume *linkedNode) (around *linkedNode, err error) {
	around, known, err := p.stays(volume)
	if err != nil || known {
		return around, err
	}
	return p.runsIn(volume.around())
}

// stays is the deployment that a deployment or a volume was realized inside, nil for the host, while the state knows it.
func (p *loadedProject) stays(n *linkedNode) (around *linkedNode, known bool, err error) {
	identity := p.refs[n]
	stays, err := stage.Stays(identity, recorded)
	if err != nil {
		return nil, false, err
	}
	var record map[string]spec.GrantKey
	if _, err := recorded(identity, stage.Placed, &record); err != nil {
		return nil, false, err
	}
	at, known := record["at"]
	if !stays || !known {
		return nil, false, nil
	}
	return p.named[publication.Inside(identity, at)], true, nil
}

// Place says where the deployment is realized, and what is there for it, and records that place.
func (s *stageHost) Place(ctx context.Context, d stage.Deployment) (parent spec.VenueOutput, mounted []stage.Mounted, err error) {
	around, err := s.load.runsIn(s.n)
	if err == nil {
		parent, err = s.call.venueInside(ctx, s.load, around)
	}
	if err == nil {
		mounted, err = s.call.mountedFor(ctx, s.load, s.n, around, d)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("realize: %s: %w", d.Identity, err)
	}
	return parent, mounted, s.Record(d.Identity, stage.Placed, map[string]spec.GrantKey{"at": publication.Where(d.Identity, s.load.refs[around])})
}

// mountedAt is the guest path where the deployment d mounts the volume node, "" when it does not: the mount's own
// path, or that of the declared mount point in d's box or a candy of it.
func (c hostCoreCall) mountedAt(p *loadedProject, d, volume *linkedNode) string {
	mounts := field(d.Resolved, "mount")
	if mounts == nil {
		return ""
	}
	for key, mount := range entries(mounts) {
		named := field(mount, "name")
		var name string
		if named != nil {
			name = named.Value
		}
		if _, at, err := c.volumeNode(p, d, key.Value, name, named != nil); err != nil || at != volume {
			continue
		}
		if path := field(mount, "path"); path != nil {
			return path.Value
		}
		return p.declaredPath(d, key.Value)
	}
	return ""
}

// declaredPath is the path of the declared mount point of that name in the box of d, or in a candy it composes.
func (p *loadedProject) declaredPath(d *linkedNode, name string) string {
	ref := p.boxOf(d)
	if ref == nil {
		return ""
	}
	declaring := []*linkedNode{ref.To}
	for _, candy := range p.composes(ref.To) {
		declaring = append(declaring, p.named[candy])
	}
	for _, candy := range declaring {
		if mount := field(field(field(candy.Resolved, "mount"), name), "path"); mount != nil {
			return mount.Value
		}
	}
	return ""
}
