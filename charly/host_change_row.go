package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/opencharly/charly/charly/internal/stage"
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
	d, err := deploymentFor(ctx, load, n)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", method, req.Identity, err)
	}
	cmd := &stage.Command{Host: newStageHost(ctx, call, load, n), Deployment: d}
	switch method {
	case opRealize:
		if cmd.Deployment.Parent, err = load.venueAround(ctx, n); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", method, req.Identity, err)
		}
		out, _, err := cmd.Realize(ctx, send)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	case opTransition:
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
// kind key, identity, body, resolved references, the volumes its mounts name and the driver its subsystem selects
// (D-DRV-1). The load gives no artifact, IR or bindings yet — core has no producer for them. The parent's venue is asked for
// a realization only: no other method takes it.
func deploymentFor(ctx context.Context, load *loadedProject, n *linkedNode) (stage.Deployment, error) {
	in, err := load.nodeInput(ctx, n)
	if err != nil {
		return stage.Deployment{}, err
	}
	_, word, err := selectedPlugin(ctx, n.subsystem())
	if err != nil {
		return stage.Deployment{}, err
	}
	mounted, err := mountedFor(ctx, load, n, in.Body)
	if err != nil {
		return stage.Deployment{}, err
	}
	return stage.Deployment{
		Mounted:   mounted,
		Key:       spec.Key(string(ClassKind) + ":" + string(n.word())),
		Identity:  load.refs[n],
		Body:      in.Body,
		Reference: in.Reference,
		Driver:    spec.SelectedDriver{n.subsystem(): word},
	}, nil
}

// mountedFor is the volume behind each mount of the deployment n: the node its `name` references, or the implicit
// inner volume of the mount (D-VOL-2), each with its references and the driver the host selects for volumes
// (D-DEF-3, D-DRV-1). A deployment written inside another is given the directory where that one mounts the same
// volume. Any other volume has to be realized where the deployment runs, which is where the deployment runs that the
// volume is written in, or the host for one written in none; else the mount is refused (D-VOL-8).
func mountedFor(ctx context.Context, load *loadedProject, n *linkedNode, body spec.Opaque) ([]stage.Mounted, error) {
	mounts, _ := body["mount"].(map[string]any)
	if len(mounts) == 0 {
		return nil, nil
	}
	_, word, err := selectedPlugin(ctx, "volume")
	if err != nil {
		return nil, err
	}
	out := make([]stage.Mounted, 0, len(mounts))
	for _, key := range slices.Sorted(maps.Keys(mounts)) {
		mount, _ := mounts[key].(map[string]any)
		name, named := mount["name"].(string)
		volume, err := volumeNode(load, n, key, name, named)
		if err != nil {
			return nil, err
		}
		in, err := load.nodeInput(ctx, volume)
		if err != nil {
			return nil, err
		}
		m := stage.Mounted{
			Mount: spec.Name(key), Identity: in.Identity, Body: in.Body, Inner: volume.Parent == n, // written in it, or the implicit one (D-VOL-5)
			Reference: in.Reference, Driver: spec.SelectedDriver{"volume": word},
		}
		var path string
		if around := n.around(); around != nil {
			path = load.mountedAt(around, volume)
		}
		if path != "" {
			m.Place = &spec.VolumePlace{Directory: spec.Directory(path)}
		} else if at, runs := volume.around().around(), n.around(); at != runs {
			return nil, callerror.Errorf("unmet", "%s runs %s and cannot mount the volume %s, which is realized %s; a deployment mounts a volume realized where it runs, or one that the deployment it is written in mounts (D-VOL-8)",
				load.refs[n], load.place(runs), in.Identity, load.place(at))
		}
		out = append(out, m)
	}
	return out, nil
}

// volumeNode is the node of the mount key of the deployment n: the one its `name` references, else the implicit
// inner volume the load made for it (D-VOL-2). A name that is no node yet is the top-level volume `deploy add`
// writes (D-DOC-4), and until it is written there is nothing to realize.
func volumeNode(load *loadedProject, n *linkedNode, key, name string, named bool) (*linkedNode, error) {
	if !named {
		return load.named[spec.Ref(string(load.refs[n])+"."+key)], nil
	}
	at := slices.IndexFunc(n.Refs, func(r nodeReference) bool { return r.Name == name })
	if at < 0 {
		return nil, callerror.Errorf("unmet", "%s: the mount %s names the volume %q, which no node is yet; `charly deploy add` writes it (D-DOC-4)", load.refs[n], key, name)
	}
	return n.Refs[at].To, nil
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

// mountedAt is the guest path where the deployment d mounts the volume node, "" when it does not: the mount's own
// path, or that of the declared mount point in d's box or a candy of it.
func (p *loadedProject) mountedAt(d, volume *linkedNode) string {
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
		if at, err := volumeNode(p, d, key.Value, name, named != nil); err != nil || at != volume {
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
