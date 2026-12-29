package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// host_authorizer.go — what core knows of a plugin and of the calls it serves, by which host_request.go judges a
// request (D-ROLE-7). An `api` key has to be listed by the caller's plugin candy under `need:` or `use:` (D-CAP-5).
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
	hostAuthMu        sync.RWMutex
	hostCallerAPIs    = map[string]map[string]bool{}             // caller identity -> api words
	hostCallerSecrets = map[string]map[spec.Name]spec.HostPath{} // caller identity -> secrets, with the host file of each
	hostCallerRepo    = map[string]string{}                      // caller identity -> the repository its words are named after
	hostCallerTree    = map[string]fs.FS{}                       // caller identity -> the files of its rev
	hostCallerCaps    = map[string]map[string]bool{}             // caller identity -> provided capabilities
	hostCoreCalls     = map[string]hostCoreCall{}                // core-issued call id -> call record
)

// hostCoreCall is the core-derived record of one core-issued call (D-PROTO-12): the capability key
// it called and its node identity. A plugin-originated host request is judged
// against the record for its call_id, never against identity or project fields the plugin asserts.
type hostCoreCall struct {
	Key      string
	Identity string
	// Context is what the call runs in. What its plugin asks of core for it runs there too, and ends with it (D-PROTO-8).
	Context context.Context
	// Caller is the plugin that serves the call, which servedCall takes from the request's context.
	Caller string
	// Artifact is the key of the artifact that the call makes, if it makes one (D-PROTO-29).
	Artifact spec.Digest
	// Holding is the directory of the store that takes what the call puts, until the call has succeeded.
	Holding string
	// found is the node of the call's request, looked up once: what is judged and what is read of it are about the
	// same node (D-ROLE-7).
	found *foundNode
}

// foundNode is a node of a call's load, looked up for the identity of the call's request.
type foundNode struct {
	ref  spec.Ref
	load *loadedProject
	n    *linkedNode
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
// as the plugin names them, and the apis and secrets it lists (D-CAP-5, D-CAP-10, D-PROTO-12).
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
	hostCallerCaps[p.Key], hostCallerRepo[p.Key], hostCallerTree[p.Key] = provides, p.Of, p.Tree
}

// pluginRepo is the repository of the plugin that serves the call. It names the plugin at every release, and as a
// candy of the project itself.
func (c hostCoreCall) pluginRepo() string {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerRepo[c.Caller]
}

// hostCallerListsAPI reports whether caller's plugin candy lists apiWord under need: or use:
// (D-CAP-5). The lookup is populated by recordHostCaller when the plugin starts.
func hostCallerListsAPI(caller, apiWord string) bool {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerAPIs[caller][apiWord]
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
		return hostCoreCall{}, callerror.Errorf("invalid", "%s: call %q is not a core-issued call (D-PROTO-12)", row, h.CallID)
	}
	rec.Caller = hostCallerFrom(ctx)
	if rec.Caller == "" || !hostCallerProvides(rec.Caller, rec.Key) {
		return hostCoreCall{}, callerror.Errorf("invalid", "%s: caller %q does not serve the call's key %s", row, rec.Caller, rec.Key)
	}
	if rec.pluginRepo() == "" {
		return hostCoreCall{}, callerror.Errorf("invalid", "%s: caller %q is of no repository, which says what is its own (D-PLUG-1)", row, rec.Caller)
	}
	if loads := loadsInValidation(rec.Context); len(loads) > 0 {
		loads[len(loads)-1].asked.Store(true)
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

// hostCallScope derives the state scope of a plugin's request for row (D-PROTO-12): the state of the deployment
// identity, where the request names one, and the records of the plugin, which stay its own at every release
// (D-PROTO-14). The state of a deployment is for the plugin of its kind and that of its driver (D-ROLE-7).
func hostCallScope(ctx context.Context, row string, identity spec.Ref, headerJSON []byte) (*statestore.Scope, error) {
	call, err := servedCall(ctx, row, headerJSON)
	if err != nil {
		return nil, err
	}
	scope := &statestore.Scope{RecordPlugin: call.pluginRepo()}
	if identity == "" {
		return scope, nil
	}
	found := foundNode{}
	call.found = &found
	n, err := call.askedNode(row, identity)
	if err != nil {
		return nil, err
	}
	owned, err := call.serves(found.load, n)
	scope.OwnsKind = func(of spec.Ref) bool { return owned && of == identity }
	return scope, err
}

// authorizeHostRow judges a request of the plugin on ctx for a row of key, and gives the call it is made for.
func authorizeHostRow(ctx context.Context, row, key string, headerJSON, payload []byte) (hostCoreCall, error) {
	role, word, ok := strings.Cut(key, ":")
	if !ok || word == "" || strings.Contains(word, ":") {
		return hostCoreCall{}, callerror.Errorf("invalid", "key %q is not <role>:<word> (D-ROLE-6)", key)
	}
	rec, err := servedCall(ctx, row, headerJSON)
	if err != nil {
		return hostCoreCall{}, err
	}
	ofNode := slices.Contains(kindMethods, row) || slices.Contains(driverMethods, row)
	switch {
	case row != opCall && !ofNode:
		return hostCoreCall{}, callerror.Errorf("invalid", "%s: core alone calls it (D-ROLE-7)", row)
	case row == opCall && role == string(ClassAPI):
		if !hostCallerListsAPI(rec.Caller, word) {
			return hostCoreCall{}, callerror.Errorf("invalid", "caller %q does not list api:%s under need or use", rec.Caller, word)
		}
		return rec, nil
	case ofNode && role == string(ClassKind):
		rec.found = &foundNode{}
		return rec, rec.startsMethod(row, word, payload)
	}
	return hostCoreCall{}, callerror.Errorf("invalid", "a plugin may not send %s to %s: it starts a method of a node under the key of the node's kind, and `call` under that of an api (D-ROLE-7)", row, key)
}
