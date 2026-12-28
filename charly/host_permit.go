package main

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// opExec is the row that runs a command in the venue of a deployment.
const opExec = "exec"

// authority is the call whose permission c has: its own, or for the call of an api that of the call it serves
// (D-ROLE-7). The node of the request stays the one of c.
func (c hostCoreCall) authority() hostCoreCall {
	found := c.found
	for c.Serves != nil {
		c = *c.Serves
	}
	c.found = found
	return c
}

// permit judges a request for a row, about the node identity where it names one, by the permissions the
// contract gives the row (D-ROLE-7). A row without one core alone calls.
func (c hostCoreCall) permit(row string, permissions []string, identity spec.Ref) error {
	c = c.authority()
	for _, permission := range permissions {
		if permitted, err := c.has(permission, row, identity); permitted || err != nil {
			return err
		}
	}
	if len(permissions) == 0 {
		return callerror.Errorf("denied", "%s: core alone calls it (D-ROLE-7)", row)
	}
	return callerror.Errorf("denied", "%s of %q: the call of %s, which plugin %s serves, has no permission for it: %s (D-ROLE-7)",
		row, identity, c.Key, c.Caller, strings.Join(permissions, " or "))
}

// permitStore is the call a `get` of a store is made for, when the permissions of the store let it in. The entries of
// the store are about no node, and a `served_command` store is listed by its own name under `host:` (D-ROLE-7).
func permitStore(ctx context.Context, store string, headerJSON []byte) (hostCoreCall, error) {
	call, err := servedCall(ctx, "get "+store, headerJSON)
	if err != nil {
		return call, err
	}
	return call, call.permit(store, spec.StorePermits[store], "")
}

// permitNode judges a request that starts a method of a node, under the word of the node's kind. The request holds the
// node and the plugin's own arguments, and nothing core derives (D-ROLE-7).
func (c hostCoreCall) permitNode(row, word string, request []byte) error {
	if len(spec.MethodPermits[row]) > 0 {
		if err := hostsvc.CheckCallerRequest(row, request); err != nil {
			return err
		}
	}
	var about spec.NodeRequest
	if err := json.Unmarshal(request, &about); err != nil {
		return callerror.Errorf("invalid", "%s: %s", row, err)
	}
	if err := c.permit(row, spec.MethodPermits[row], about.Identity); err != nil {
		return err
	}
	n, err := c.foundNode(row, about.Identity)
	if err != nil {
		return err
	}
	if n == nil || string(n.word()) != word {
		return callerror.Errorf("denied", "%s: %q is no node of the kind %s (D-ROLE-7)", row, about.Identity, word)
	}
	return nil
}

// has reports whether the call has a permission for a row, about the node identity. A request that names no node is
// about none, so no document is loaded for it.
func (c hostCoreCall) has(permission, row string, identity spec.Ref) (bool, error) {
	switch permission {
	case "always":
		return true, nil
	case "project_node":
		if identity == "" {
			return false, nil
		}
		n, err := c.foundNode(row, identity)
		return n != nil, err
	case "own_deployment":
		if identity == "" {
			return false, nil
		}
		n, err := c.foundNode(row, identity)
		if n == nil {
			return false, err
		}
		return c.serves(n)
	case "served_command":
		return c.commands(row), nil
	}
	return false, nil
}

// commands reports whether the call is the run of a command whose plugin's candy lists the row.
func (c hostCoreCall) commands(row string) bool {
	return strings.HasPrefix(c.Key, string(ClassCommand)+":") && c.Method == opRun && hostCallerListsRow(c.Caller, row)
}

// foundNode is the node of ref in the call's load, looked up once for the call: permitNode and what reads the node
// share the one lookup (D-ROLE-7).
func (c hostCoreCall) foundNode(row string, ref spec.Ref) (*linkedNode, error) {
	if c.found != nil && c.found.ref == ref {
		return c.found.n, nil
	}
	load, n, err := c.node(row, ref)
	if err != nil {
		return nil, err
	}
	if c.found != nil {
		*c.found = foundNode{ref: ref, load: load, n: n}
	}
	return n, nil
}

// permitVenue judges a request that runs in the venue of a deployment, whose node it leaves in c.found. Beyond the
// permissions of its row, a plugin reaches a venue its own deployment is written in, and a check the venue it observes
// (D-ROLE-7).
func (c hostCoreCall) permitVenue(row string, identity spec.Ref) error {
	c = c.authority()
	venue := string(identity)
	n, err := c.foundNode(row, identity)
	if err != nil {
		return err
	}
	if n == nil {
		return callerror.Errorf("denied", "%s of %q: it is no node of the call (D-ROLE-7)", row, venue)
	}
	if c.observes(venue) {
		return nil
	}
	var unknown error // the driver of an inner one that nothing serves, which matters only when no other one permits it
	for _, ref := range slices.Sorted(maps.Keys(c.found.load.named)) {
		if !strings.HasPrefix(string(ref), venue+".") {
			continue
		}
		serves, err := c.serves(c.found.load.named[ref])
		if serves {
			return nil
		}
		unknown = cmp.Or(unknown, err)
	}
	refused := c.permit(row, spec.MethodPermits[row], identity)
	if refused == nil {
		return nil
	}
	return cmp.Or(unknown, refused)
}

// observes reports whether the call is a check that observes venue.
func (c hostCoreCall) observes(venue string) bool {
	c = c.authority()
	return venue != "" && venue == c.Identity && strings.HasPrefix(c.Key, string(ClassVerb)+":")
}

// serves reports whether n is a deployment whose kind or driver the plugin that serves the call serves.
// Core records no driver that realized a deployment, so its driver is the one its subsystem selects (D-DRV-1).
func (c hostCoreCall) serves(n *linkedNode) (bool, error) {
	if !n.deployment() || n.Plugin.Key == c.Caller {
		return n.deployment(), nil
	}
	if !hostCallerDrives(c.Caller) {
		return false, nil
	}
	driver, _, err := selectedPlugin(c.Context, n.subsystem())
	return driver.Key == c.Caller, err
}

// subsystem is the one whose driver drives the deployment n: that of its kind's word, or that of the deployment it is
// written in, whose row names the inner kinds its driver drives itself (D-DRV-1).
func (n *linkedNode) subsystem() string {
	if n.Parent != nil && !n.IsBeside && slices.Contains(n.Parent.Project.kinds.Kinds[n.Parent.Kind].Drive, string(n.word())) {
		return n.Parent.subsystem()
	}
	return string(n.word())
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

// hostCallerListsRow reports whether the plugin's candy lists the row under `host`.
func hostCallerListsRow(caller, row string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerRows[caller][row]
}

// permittedVenue is the call that a host `exec` is made for, and the deployment whose venue it runs in, when it may run
// there. A check that names none runs in the venue it observes (D-VENUE-5).
func permittedVenue(ctx context.Context, identity spec.Ref, headerJSON []byte) (hostCoreCall, spec.Ref, error) {
	call, err := servedCall(ctx, opExec, headerJSON)
	if err != nil {
		return call, "", err
	}
	call.found = &foundNode{}
	if observed := call.authority().Identity; identity == "" && call.observes(observed) {
		identity = spec.Ref(observed)
	}
	return call, identity, call.permitVenue(opExec, identity)
}

// hostVenue is the context of the call that a host `exec` is made for, and the venue it runs in: the one core made the
// call in, and otherwise the one the driver of the deployment gives (D-VENUE-5).
func hostVenue(ctx context.Context, identity spec.Ref, headerJSON []byte) (context.Context, spec.DeployExecutor, error) {
	call, identity, err := permittedVenue(ctx, identity, headerJSON)
	if err != nil {
		return nil, nil, err
	}
	if ex := call.heldVenue(identity); ex != nil {
		return call.Context, ex, nil
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, in, err := deploymentDriver(ctx, opExec, call, identity)
	if err != nil {
		return nil, nil, err
	}
	venue, err := venueOf(ctx, driver, opExec, identity, in)
	if err != nil {
		return nil, nil, err
	}
	ex, err := specexec.VenueFromOutput(venue)
	if err != nil {
		return nil, nil, callerror.Errorf("unmet", "%s of %q: %s", opExec, identity, err)
	}
	return call.Context, ex, nil
}
