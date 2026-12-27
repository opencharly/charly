package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// hostChangeRow answers a plugin's request for one of the methods that change a deployment — `realize`,
// `transition`, `capture` and `restore` (D-ROLE-7). It checks the #CallerRequest against callerRequest.<method>,
// permits it by the row's rule, refuses it while nodes are resolved or validated, derives the deployment from the
// load and runs its stages through charly/internal/stage with the receipt stageHost (D-ROLE-1, D-DEP-4, D-DRV-1).
// What it answers is the row's output: #RealizeOutput, #Done, #CaptureOutput or #Done.
func hostChangeRow(ctx context.Context, method, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error) {
	switch method {
	case opRealize, opTransition, opCapture, opRestore:
	default:
		return nil, callerror.Errorf("unavailable", "%s: core runs no stage for it", method)
	}
	if err := hostsvc.CheckCallerRequest(method, payload); err != nil {
		return nil, err
	}
	call, err := authorizeHostRow(ctx, method, key, headerJSON, payload)
	if err != nil {
		return nil, err
	}
	if role, _, _ := strings.Cut(key, ":"); role != string(ClassKind) {
		return nil, callerror.Errorf("denied", "%s: the request names the kind of the node, never its driver (D-ROLE-7)", method)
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
	load, n, err := call.node(method, req.Identity)
	if err != nil {
		return nil, err
	}
	if n == nil || !n.deployment() {
		return nil, callerror.Errorf("denied", "%s: %q is no deployment of the call (D-ROLE-7)", method, req.Identity)
	}
	ctx, end := call.within(ctx)
	defer end()
	d, err := deploymentFor(ctx, load, n)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", method, req.Identity, err)
	}
	cmd := &stage.Command{Host: &stageHost{ctx: ctx, call: call, load: load, n: n}, Deployment: d}
	switch method {
	case opRealize:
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
	default: // opRestore
		// The caller's `from` names a capture of the deployment; core keeps no capture record or artifact yet, so
		// the driver's #RestoreInput (its artifact and process) cannot be derived (D-CAPTURE-5).
		return nil, callerror.Errorf("unmet", "restore: the capture %q has no recorded artifact in core yet", req.From)
	}
}

// deploymentFor is what core derives of the deployment node n from the load for the stage sequencer (D-ROLE-7): its
// kind key, identity, body, resolved references and the driver its subsystem selects (D-DRV-1). The load gives no
// artifact, IR, bindings, volume places or parent venue yet — core has no producer for them.
func deploymentFor(ctx context.Context, load *loadedProject, n *linkedNode) (stage.Deployment, error) {
	in, err := load.nodeInput(ctx, n)
	if err != nil {
		return stage.Deployment{}, err
	}
	_, word, err := selectedPlugin(ctx, n.subsystem())
	if err != nil {
		return stage.Deployment{}, err
	}
	return stage.Deployment{
		Key:       spec.Key(string(ClassKind) + ":" + string(n.word())),
		Identity:  load.refs[n],
		Body:      in.Body,
		Reference: in.Reference,
		Driver:    spec.SelectedDriver{n.subsystem(): word},
	}, nil
}
