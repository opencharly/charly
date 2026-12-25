package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// host_authorizer.go — whether core relays a request that a plugin sends to its host service. It goes by the
// role of the key: a `host` row is answered by the host service and never relayed; an `api` key has to be
// listed by the caller's plugin candy under `need:` or `use:` (D-CAP-5); a kind method has to name a node of
// the call's project. Every other request is answered `denied`.
//
// The caller is derived by core (D-PROTO-12): the per-plugin host socket (out-of-process) or the
// in-proc call sets the caller on ctx before the relay runs — never from anything the plugin
// asserts on the wire.

type hostCallerKey struct{}

// withHostCaller threads the calling plugin's identity onto ctx.
func withHostCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, hostCallerKey{}, caller)
}

// hostCallerFrom returns the calling plugin's identity, or "" when core did not set one.
func hostCallerFrom(ctx context.Context) string {
	c, _ := ctx.Value(hostCallerKey{}).(string)
	return c
}

// hostAuthMu guards the records below, which these checks read.
var (
	hostAuthMu          sync.RWMutex
	hostCallerAPIs      = map[string]map[string]bool{}             // caller identity -> api words
	hostCallerSecrets   = map[string]map[spec.Name]spec.HostPath{} // caller identity -> secrets, with the host file of each
	hostCallerCaps      = map[string]map[string]bool{}             // caller identity -> provided capabilities
	hostProjectNodes    = map[string]map[string]bool{}             // project digest -> node identities
	hostDeploymentOwner = map[string]map[string]string{}           // project digest -> deployment identity -> the plugin that serves its kind
	hostCoreCalls       = map[string]hostCoreCall{}                // core-issued call id -> call record
	activeProjectDigest string
)

// hostCoreCall is the core-derived record of one core-issued call (D-PROTO-12): the capability key
// it called, its project digest and its node identity. A plugin-originated host request is judged
// against the record for its call_id, never against identity or project fields the plugin asserts.
type hostCoreCall struct {
	Key      string
	Project  string
	Identity string
	// Context is what the call runs in. What its plugin asks of core for it runs there too, and ends with it (D-PROTO-8).
	Context context.Context
	ID      string
}

// recordCoreCall records a call core makes, until forgetCoreCall ends it.
func recordCoreCall(callID string, call hostCoreCall) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	call.ID = callID
	hostCoreCalls[callID] = call
}

func forgetCoreCall(callID string) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	delete(hostCoreCalls, callID)
}

// hostCoreCallByID returns the core-issued record for callID.
func hostCoreCallByID(callID string) (hostCoreCall, bool) {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	rec, ok := hostCoreCalls[callID]
	return rec, ok
}

// recordHostCaller records, before the plugin p can call core, what its document states: the keys it serves,
// as the plugin names them, and the apis and secrets it may ask for (D-CAP-5, D-CAP-10, D-PROTO-12).
func recordHostCaller(p servingPlugin) {
	apis, provides := map[string]bool{}, map[string]bool{}
	for _, word := range p.APIs {
		apis[string(word)] = true
	}
	for _, key := range p.Provide {
		provides[string(key)] = true
	}
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	hostCallerAPIs[p.Key], hostCallerSecrets[p.Key] = apis, p.Secrets
	hostCallerCaps[p.Key] = provides
}

// hostCallerListsAPI reports whether caller's plugin candy lists apiWord under need: or use:
// (D-CAP-5). The lookup is populated by recordHostCaller when the plugin starts.
func hostCallerListsAPI(caller, apiWord string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerAPIs[caller][apiWord]
}

// recordProjectNodes registers the node identities of a loaded project under its digest.
func recordProjectNodes(project string, nodes map[string]bool) {
	if project == "" {
		return
	}
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	hostProjectNodes[project] = nodes
}

// recordDeploymentOwners records, for each deployment of a loaded project, the plugin that serves its kind.
func recordDeploymentOwners(project string, owners map[string]string) {
	if project == "" {
		return
	}
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	hostDeploymentOwner[project] = owners
}

// hostCallerProvides reports whether caller's plugin candy provides capability.
func hostCallerProvides(caller, capability string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerCaps[caller][capability]
}

// servedCall is the call the plugin on ctx serves while it sends a request for row. The request's header names it,
// and core judges by its own record of it (D-PROTO-12).
func servedCall(ctx context.Context, row string, headerJSON []byte) (hostCoreCall, error) {
	var h struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return hostCoreCall{}, callerror.Errorf("invalid", "%s: the call header: %s", row, err)
	}
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok {
		return hostCoreCall{}, callerror.Errorf("denied", "%s: call %q is not a core-issued call (D-PROTO-12)", row, h.CallID)
	}
	if caller := hostCallerFrom(ctx); caller == "" || !hostCallerProvides(caller, rec.Key) {
		return hostCoreCall{}, callerror.Errorf("denied", "%s: caller %q does not serve the call's key %s", row, caller, rec.Key)
	}
	return rec, nil
}

// within is the context of what core does for a request, on ctx, that is made for this call: it ends with the
// request, and with the call.
func (c hostCoreCall) within(ctx context.Context) (context.Context, context.CancelFunc) {
	bound, cancel := withDeadlineOf(c.Context, ctx)
	stop := context.AfterFunc(ctx, func() {
		// At the deadline of the request the context ends by itself, and says so.
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			cancel()
		}
	})
	return withHostCaller(bound, hostCallerFrom(ctx)), func() {
		stop()
		cancel()
	}
}

// hostCallScope derives the state scope of a plugin's request (D-PROTO-12): the caller may read, write
// and commit the state of exactly the deployments of the call's project whose kind it serves.
func hostCallScope(ctx context.Context, headerJSON []byte) *statestore.Scope {
	rec, err := servedCall(ctx, "state", headerJSON)
	if err != nil || rec.Project == "" {
		return nil
	}
	caller := hostCallerFrom(ctx)
	return &statestore.Scope{
		OwnsKind: func(identity spec.Ref) bool {
			hostAuthMu.RLock()
			owner := hostDeploymentOwner[rec.Project][string(identity)]
			hostAuthMu.RUnlock()
			return owner == caller
		},
		RecordPlugin: caller,
	}
}

// hostNodeInCallProject reports whether node is in the call's project. The lookup is populated by
// recordProjectNodes when a project is loaded.
func hostNodeInCallProject(project, node string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostProjectNodes[project][node]
}

// authorizeHostRow judges a request of the plugin on ctx for a row of key, and gives the call it is made for.
func authorizeHostRow(ctx context.Context, row, key string, headerJSON, payload []byte) (hostCoreCall, error) {
	role, word, ok := strings.Cut(key, ":")
	if !ok || word == "" || strings.Contains(word, ":") {
		return hostCoreCall{}, callerror.Errorf("denied", "key %q is not <role>:<word> (D-ROLE-6)", key)
	}
	rec, err := servedCall(ctx, row, headerJSON)
	if err != nil {
		return hostCoreCall{}, err
	}
	if rec.Project == "" {
		return hostCoreCall{}, callerror.Errorf("denied", "call %q carries no project", rec.ID)
	}
	var h struct {
		Project string `json:"project"`
	}
	_ = json.Unmarshal(headerJSON, &h)
	if h.Project != "" && h.Project != rec.Project {
		return hostCoreCall{}, callerror.Errorf("denied", "call %q names project %q, core recorded %q", rec.ID, h.Project, rec.Project)
	}
	caller := hostCallerFrom(ctx)
	switch role {
	case "host":
		return hostCoreCall{}, callerror.Errorf("denied", "host row %s is answered by the host service, not relayed", row)
	case "api":
		if hostCallerListsAPI(caller, word) {
			return rec, nil
		}
		return hostCoreCall{}, callerror.Errorf("denied", "caller %q does not list api:%s under need or use", caller, word)
	case "kind":
		var node spec.NodeInput
		_ = json.Unmarshal(payload, &node)
		if node.Identity != "" && hostNodeInCallProject(rec.Project, string(node.Identity)) {
			return rec, nil
		}
		return hostCoreCall{}, callerror.Errorf("denied", "%s is not a kind method of a node in the call's project", key)
	}
	return hostCoreCall{}, callerror.Errorf("denied", "a plugin may not call %s", key)
}

// hostExecCall is the context of the call a host `exec` request is made for, or nil when it may not run: the caller
// serves that call and the key whose call bound the venue, and the venue is that call's node or a node of its
// project (D-PROTO-12).
func hostExecCall(ctx context.Context, identity, owner string, headerJSON []byte) context.Context {
	rec, err := servedCall(ctx, "exec", headerJSON)
	if err != nil || rec.Project == "" || !hostCallerProvides(hostCallerFrom(ctx), owner) {
		return nil
	}
	if identity == "" || rec.Identity != identity && !hostNodeInCallProject(rec.Project, identity) {
		return nil
	}
	return rec.Context
}
