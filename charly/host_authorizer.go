package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// host_authorizer.go — D-ROLE-7's closed permission list for a request a plugin sends to its host
// service: core permits a request by its key's role — a `host` row as §4.6 states (answered by the
// host service itself, never relayed), an `api` key the caller's plugin candy lists under `need:`
// or `use:` (D-CAP-5), or a `kind` method of a node in the call's project; every other request is
// answered `denied`.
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

// hostAuthMu guards the process-wide records D-ROLE-7 reads: the api words each loaded plugin
// candy lists under need:/use:, and the node identities of each loaded project (keyed by the
// project digest carried in call headers).
var (
	hostAuthMu            sync.RWMutex
	hostCallerAPIs        = map[string]map[string]bool{}             // caller identity -> api words
	hostCallerSecrets     = map[string]map[spec.Name]spec.HostPath{} // caller identity -> secrets, with the host file of each
	hostCallerCaps        = map[string]map[string]bool{}             // caller identity -> provided capabilities
	hostCallerPlugins     = map[string]string{}                      // caller identity -> logical plugin (candy) name
	hostProjectNodes      = map[string]map[string]bool{}             // project digest -> node identities
	hostProjectDeployKind = map[string]map[string]string{}           // project digest -> deployment identity -> kind word
	hostCoreCalls         = map[string]hostCoreCall{}                // core-issued call id -> call record
	activeProjectDigest   string
)

// hostCoreCall is the core-derived record of one core-issued call (D-PROTO-12): the capability key
// it called, its project digest and its node identity. A plugin-originated host request is judged
// against the record for its call_id, never against identity or project fields the plugin asserts.
type hostCoreCall struct {
	Key      string
	Project  string
	Identity string
	Deadline time.Time
}

// recordCoreCall records a call core makes, until forgetCoreCall ends it.
func recordCoreCall(callID string, call hostCoreCall) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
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
	hostCallerCaps[p.Key], hostCallerPlugins[p.Key] = provides, p.Key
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

// recordProjectDeployKinds registers each deployment identity's kind word (its target) for a
// loaded project, keyed by the project digest (D-PROTO-12, DESIGN §4.6).
func recordProjectDeployKinds(project string, kinds map[string]string) {
	if project == "" {
		return
	}
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	hostProjectDeployKind[project] = kinds
}

// hostCallerProvides reports whether caller's plugin candy provides capability.
func hostCallerProvides(caller, capability string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerCaps[caller][capability]
}

// hostCallerPluginName is the logical plugin (candy) name behind a caller identity.
func hostCallerPluginName(caller string) string {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerPlugins[caller]
}

// hostCallScope derives the state scope of a plugin-originated host call (D-PROTO-12): the
// caller may read, write and commit the state of exactly the deployments whose kind its plugin
// owns (a kind:<word> capability matching the deployment's kind) in the active project.
func hostCallScope(caller string, ctx context.Context, headerJSON []byte) *statestore.Scope {
	if caller == "" {
		caller = hostCallerFrom(ctx)
	}
	if caller == "" {
		return nil
	}
	var h struct {
		CallID string `json:"call_id"`
	}
	if len(headerJSON) == 0 || json.Unmarshal(headerJSON, &h) != nil || h.CallID == "" {
		return nil
	}
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok || rec.Project == "" {
		return nil
	}
	project := rec.Project
	return &statestore.Scope{
		OwnsKind: func(identity spec.Ref) bool {
			hostAuthMu.RLock()
			kind := hostProjectDeployKind[project][string(identity)]
			hostAuthMu.RUnlock()
			return kind != "" && hostCallerProvides(caller, "kind:"+kind)
		},
		RecordPlugin: hostCallerPluginName(caller),
	}
}

// hostNodeInCallProject reports whether node is in the call's project (D-ROLE-7: "a kind method of
// a node in the call's project"). The lookup is populated by recordProjectNodes when a project is
// loaded.
func hostNodeInCallProject(project, node string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostProjectNodes[project][node]
}

// authorizeHostRow applies D-ROLE-7 to a request of a plugin for a row of key, and gives the call it is made for.
func authorizeHostRow(caller, row, key string, headerJSON, payload []byte) (hostCoreCall, error) {
	role, word, ok := strings.Cut(key, ":")
	if !ok || word == "" || strings.Contains(word, ":") {
		return hostCoreCall{}, callerror.Errorf("denied", "key %q is not <role>:<word> (D-ROLE-6)", key)
	}
	var h struct {
		CallID  string `json:"call_id"`
		Project string `json:"project"`
	}
	_ = json.Unmarshal(headerJSON, &h)
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok {
		return hostCoreCall{}, callerror.Errorf("denied", "call %q is not a core-issued call (D-PROTO-12)", h.CallID)
	}
	if rec.Project == "" {
		return hostCoreCall{}, callerror.Errorf("denied", "call %q carries no project", h.CallID)
	}
	if h.Project != "" && h.Project != rec.Project {
		return hostCoreCall{}, callerror.Errorf("denied", "call %q names project %q, core recorded %q", h.CallID, h.Project, rec.Project)
	}
	if caller == "" || !hostCallerProvides(caller, rec.Key) {
		return hostCoreCall{}, callerror.Errorf("denied", "caller %q does not serve the call's key %s", caller, rec.Key)
	}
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

// hostExecAllowed authorizes a host `exec` request: the caller serves the venue's owning
// capability key, and when the call header names a core-issued call, the venue identity is the
// call's node or a node in its project (D-PROTO-12, DESIGN §4.6).
func hostExecAllowed(caller string) func(ctx context.Context, identity, owner string, headerJSON []byte) bool {
	return func(ctx context.Context, identity, owner string, headerJSON []byte) bool {
		c := caller
		if c == "" {
			c = hostCallerFrom(ctx)
		}
		if c == "" || !hostCallerProvides(c, owner) {
			return false
		}
		if len(headerJSON) == 0 {
			return false
		}
		var h struct {
			CallID string `json:"call_id"`
		}
		if err := json.Unmarshal(headerJSON, &h); err != nil || h.CallID == "" {
			return false
		}
		rec, ok := hostCoreCallByID(h.CallID)
		if !ok || rec.Project == "" {
			return false
		}
		if rec.Identity != "" && rec.Identity == identity {
			return true
		}
		return hostNodeInCallProject(rec.Project, identity)
	}
}
