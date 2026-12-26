package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// authority is the call whose permission c has: its own, or for the call of an api that of the call it serves
// (D-ROLE-7).
func (c hostCoreCall) authority() hostCoreCall {
	for c.Serves != nil {
		c = *c.Serves
	}
	return c
}

// permit judges a request for a row, about the node identity where it names one, by the permissions the
// contract gives the row (D-ROLE-7). A row without one core alone calls.
func (c hostCoreCall) permit(row string, permissions []string, identity spec.Ref) error {
	c = c.authority()
	for _, permission := range permissions {
		if c.has(permission, row, string(identity)) {
			return nil
		}
	}
	if len(permissions) == 0 {
		return callerror.Errorf("denied", "%s: core alone calls it (D-ROLE-7)", row)
	}
	return callerror.Errorf("denied", "%s of %q: the call of %s, which plugin %s serves, has no permission for it: %s (D-ROLE-7)",
		row, identity, c.Key, c.Caller, strings.Join(permissions, " or "))
}

// permitStore is the call a `get` of a store is made for, when the permissions of the store let it in. The entries of
// the store are about no node.
func permitStore(ctx context.Context, store string, headerJSON []byte) (hostCoreCall, error) {
	call, err := servedCall(ctx, "get "+store, headerJSON)
	if err != nil {
		return call, err
	}
	return call, call.permit("get", spec.StorePermits[store], "")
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
	project, err := projectOfCall(row)
	if err != nil {
		return err
	}
	if n := project.named[about.Identity]; n == nil || string(n.word()) != word {
		return callerror.Errorf("denied", "%s: %q is no node of the kind %s (D-ROLE-7)", row, about.Identity, word)
	}
	return nil
}

func (c hostCoreCall) has(permission, row, identity string) bool {
	switch permission {
	case "always":
		return true
	case "project_node":
		return hostNodeInCallProject(c.Project, identity)
	case "own_deployment":
		return c.ownsDeployment(func(deployment string) bool { return deployment == identity })
	case "served_command":
		return strings.HasPrefix(c.Key, string(ClassCommand)+":") && c.Method == opRun && hostCallerListsRow(c.Caller, row)
	}
	return false
}

// permitVenue judges a request that runs in the venue of a deployment. Beyond the permissions of its row, a
// plugin reaches a venue its own deployment is written in, and a check the venue it observes (D-ROLE-7).
func (c hostCoreCall) permitVenue(row string, identity spec.Ref) error {
	venue := string(identity)
	if c.observes(venue) {
		return nil
	}
	c = c.authority()
	if !hostNodeInCallProject(c.Project, venue) {
		return callerror.Errorf("denied", "%s of %q: it is no node of the project of the call (D-ROLE-7)", row, venue)
	}
	if c.ownsDeployment(func(deployment string) bool { return strings.HasPrefix(deployment, venue+".") }) {
		return nil
	}
	return c.permit(row, spec.MethodPermits[row], identity)
}

// observes reports whether the call is a check that observes venue.
func (c hostCoreCall) observes(venue string) bool {
	c = c.authority()
	return venue != "" && venue == c.Identity && strings.HasPrefix(c.Key, string(ClassVerb)+":")
}

// ownsDeployment reports whether the plugin that serves the call serves the kind of a deployment of its project
// that is meant.
func (c hostCoreCall) ownsDeployment(meant func(deployment string) bool) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	for deployment, owner := range hostDeploymentOwner[c.Project] {
		if owner == c.Caller && meant(deployment) {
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

// hostExecCall is the context of the call a host `exec` request is made for and the identity whose venue it runs in,
// when it may run there. A check that names none runs in the venue it observes (D-VENUE-5).
func hostExecCall(ctx context.Context, identity spec.Ref, headerJSON []byte) (context.Context, spec.Ref, error) {
	call, err := servedCall(ctx, "exec", headerJSON)
	if err != nil {
		return nil, "", err
	}
	if observed := call.authority().Identity; identity == "" && call.observes(observed) {
		identity = spec.Ref(observed)
	}
	return call.Context, identity, call.permitVenue("exec", identity)
}
