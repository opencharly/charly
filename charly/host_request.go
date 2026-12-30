package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// opExec is the row that runs a command in the venue of a deployment.
const opExec = "exec"

// kindMethods and driverMethods are the methods of a node that a plugin may start (D-ROLE-10): those of its kind, of
// which only a candy has `build`, and those of its driver, which only a deployment has.
var (
	kindMethods   = []string{opValidate, opResolve, opMigrate, opBuild}
	driverMethods = []string{opRealize, opTransition, opStatus, opLog, opCopy, opConsole, opVenue, opCapture, opRestore}
)

// startsMethod judges a request that starts a method of a node, under the word of the node's kind (D-ROLE-10).
func (c hostCoreCall) startsMethod(row, word string, request []byte) error {
	if err := hostsvc.CheckCallerRequest(row, request); err != nil {
		return err
	}
	var about spec.NodeRequest
	if err := json.Unmarshal(request, &about); err != nil {
		return callerror.Errorf("invalid", "%s: %s", row, err)
	}
	n, err := c.askedNode(row, about.Identity)
	if err != nil {
		return err
	}
	if string(n.word()) != word {
		return callerror.Errorf("invalid", "%s: %q is of the kind %s, not %s (D-ROLE-7)", row, about.Identity, n.word(), word)
	}
	if row == opBuild && word != defaultKind {
		return callerror.Errorf("invalid", "%s: %q is of the kind %s, and only a candy is built (D-ROLE-7)", row, about.Identity, word)
	}
	if slices.Contains(driverMethods, row) {
		return n.isDeployment(row, about.Identity)
	}
	return nil
}

// isDeployment refuses a request for a method that only a deployment has.
func (n *linkedNode) isDeployment(row string, identity spec.Ref) error {
	if n.deployment() {
		return nil
	}
	return callerror.Errorf("invalid", "%s: %q is of the kind %s, which is no deployment (D-ROLE-7)", row, identity, n.word())
}

// askedNode is the node a request names. The call keeps it in found, so that what is judged is what is used.
func (c hostCoreCall) askedNode(row string, identity spec.Ref) (*linkedNode, error) {
	load, n, err := c.node(row, identity)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, callerror.Errorf("not_found", "%s of %q: it is no node of the call (D-ROLE-7)", row, identity)
	}
	if c.found != nil {
		*c.found = foundNode{ref: identity, load: load, n: n}
	}
	return n, nil
}

// serves reports whether n of load is a deployment whose kind or driver the plugin that serves the call serves
// (D-DRV-1).
func (c hostCoreCall) serves(load *loadedProject, n *linkedNode) (bool, error) {
	if !n.deployment() || n.Plugin.Key == c.Caller {
		return n.deployment(), nil
	}
	if !hostCallerDrives(c.Caller) {
		return false, nil
	}
	records, subsystem := load.drivenBy(n)
	driver, _, err := driverPlugin(c.Context, subsystem, records)
	return driver.Key == c.Caller, err
}

// hostCallerDrives reports whether the plugin serves a driver.
func hostCallerDrives(caller string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	for capability := range hostCallerCaps[caller] {
		if strings.HasPrefix(capability, "driver:") {
			return true
		}
	}
	return false
}

// venueCall is the call that a host `exec` or `forward` is made for, and the deployment whose venue it is about. A check
// that names none means the venue it observes (D-VENUE-5).
func venueCall(ctx context.Context, row string, identity spec.Ref, headerJSON []byte) (hostCoreCall, spec.Ref, error) {
	call, err := servedCall(ctx, row, headerJSON)
	if err != nil {
		return call, "", err
	}
	if role, _, _ := strings.Cut(call.Key, ":"); identity == "" && role == string(ClassVerb) {
		identity = spec.Ref(call.Identity)
	}
	if identity == "" {
		return call, "", callerror.Errorf("invalid", "%s: the request names no deployment, and the call of %s observes none (D-VENUE-5)", row, call.Key)
	}
	call.found = &foundNode{}
	_, err = call.askedNode(row, identity)
	return call, identity, err
}

// hostVenue is the context of the call that a host `exec` or `forward` is made for, and the venue of the deployment as its
// driver gives it, reached through those of the deployments around it (D-VENUE-5, D-NEST-5).
func hostVenue(ctx context.Context, row string, identity spec.Ref, headerJSON []byte) (context.Context, spec.DeployExecutor, error) {
	call, identity, err := venueCall(ctx, row, identity, headerJSON)
	if err != nil {
		return nil, nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	if err := reachable(call, row, identity); err != nil {
		return nil, nil, err
	}
	venue, err := call.venueAt(ctx, call.found.load, call.found.n, row)
	if err != nil {
		return nil, nil, err
	}
	ex, err := specexec.VenueFromOutput(venue)
	if err != nil {
		return nil, nil, callerror.Errorf("unmet", "%s of %q needs a command there: %s", row, identity, err)
	}
	return call.Context, ex, nil
}
