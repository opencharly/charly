package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/opencharly/sdk/auditkit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

var (
	hostVenuesOnce sync.Once
	hostVenuesInst *hostsvc.Venues

	hostStoreOnce sync.Once
	hostStoreInst *statestore.Store

	hostServerOnce sync.Once
	hostServerInst *hostsvc.Server
)

// hostVenues is the process-wide identity → live venue executor registry.
func hostVenues() *hostsvc.Venues {
	hostVenuesOnce.Do(func() { hostVenuesInst = hostsvc.NewVenues() })
	return hostVenuesInst
}

// hostStateStore opens the deployment state store under the state root once (nil when it cannot
// open; the get/put/commit rows then answer unavailable).
func hostStateStore() *statestore.Store {
	hostStoreOnce.Do(func() {
		if st, err := statestore.OpenDefault(); err == nil {
			hostStoreInst = st
		}
	})
	return hostStoreInst
}

// coreHostServer is the host service of a caller that is no plugin of this process.
func coreHostServer() *hostsvc.Server {
	hostServerOnce.Do(func() {
		hostServerInst = &hostsvc.Server{
			Venues:      hostVenues(),
			Store:       hostStateStore(),
			ExecAllowed: hostExecAllowed(""),
			ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
				return hostCallScope(hostCallerFrom(ctx), ctx, headerJSON)
			},
			OnSecret:  hostSecretRow,
			Relay:     relayHostRow,
			OnProject: hostProjectRow,
			OnClosure: hostClosureRow,
			OnReport:  hostReportRow,
			OnAudit:   hostAuditRow,
		}
	})
	return hostServerInst
}

// coreHostServerFor is the host service of one plugin. Core knows by it who calls (D-PROTO-12).
func coreHostServerFor(caller string) *hostsvc.Server {
	return &hostsvc.Server{
		Venues:      hostVenues(),
		Store:       hostStateStore(),
		ExecAllowed: hostExecAllowed(caller),
		ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
			return hostCallScope(caller, ctx, headerJSON)
		},
		OnSecret: func(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error) {
			return hostSecretRow(withHostCaller(ctx, caller), name, headerJSON)
		},
		Relay: func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
			return relayHostRow(withHostCaller(ctx, caller), row, key, payload, headerJSON)
		},
		OnProject: func(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
			return hostProjectRow(withHostCaller(ctx, caller), payload, headerJSON)
		},
		OnClosure: func(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
			return hostClosureRow(withHostCaller(ctx, caller), payload, headerJSON)
		},
		OnReport: hostReportRow,
		OnAudit:  hostAuditRow,
	}
}

// relayHostRow forwards a row a plugin sent to its host service to the plugin that serves the key
// (D-ROLE-3), as a call of its own: its header is new, and it ends no later than the caller's.
func relayHostRow(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
	caller := hostCallerFrom(ctx)
	call, err := authorizeHostRow(caller, row, key, headerJSON, payload)
	if err != nil {
		return nil, err
	}
	prov, err := relayTarget(ctx, hostCallerPluginName(caller), key, payload)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	// What a plugin asks for a call ends when that call does (D-PROTO-8).
	ctx, cancel := context.WithDeadline(ctx, call.Deadline)
	defer cancel()
	var about struct {
		Identity spec.Ref `json:"identity"`
	}
	if strings.HasPrefix(key, "kind:") {
		if err := json.Unmarshal(payload, &about); err != nil {
			return nil, err
		}
	}
	return callProvider(ctx, prov, row, about.Identity, payload)
}

// relayTarget is what serves a key for a call of the plugin caller: a kind's method the plugin of the node
// it names, any other key the plugin it resolves to for the caller (D-PLUG-8).
func relayTarget(ctx context.Context, caller, key string, payload []byte) (provider, error) {
	role, word, _ := strings.Cut(key, ":")
	if role != string(ClassKind) {
		project, err := thisProject()
		if err != nil {
			return provider{}, err
		}
		p, err := project.serves(caller, spec.Key(key))
		if err != nil {
			return provider{}, callerror.Errorf("unmet", "%s %s", key, err)
		}
		return providerIn(ctx, p, ProviderClass(role), word)
	}
	var request spec.NodeRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		return provider{}, err
	}
	project, err := projectOfCall(key)
	if err != nil {
		return provider{}, err
	}
	n := project.named[request.Identity]
	if n == nil || string(n.word()) != word {
		return provider{}, callerror.Errorf("denied", "%s: %q is no such node of the call's project", key, request.Identity)
	}
	return providerIn(ctx, n.Plugin, ClassKind, n.Kind)
}

// callProviderRow sends one row to the plugin that serves its key, with the header as it is. The request and the
// answer are what the method table says, whoever wrote them (D-PROTO-6).
func callProviderRow(ctx context.Context, prov provider, row string, payload, headerJSON []byte) ([]byte, error) {
	what := row + " " + string(prov.key) + " of plugin " + prov.plugin
	if !prov.serves(row) {
		return nil, fmt.Errorf("%s: the plugin serves no such method", what)
	}
	if err := hostsvc.CheckInput(row, payload); err != nil {
		return nil, fmt.Errorf("%s: its request: %w", what, err)
	}
	var node struct {
		Identity spec.Ref `json:"identity"`
	}
	_ = json.Unmarshal(payload, &node) // the payload of most rows names no node
	raw, err := invokeRowRaw(prov.callContext(ctx, node.Identity), prov.client, row, payload, headerJSON)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if row == opRun { // its answer is the exit status, which runTerminalRow has read from the stream
		return nil, nil
	}
	if err := hostsvc.CheckOutput(row, raw); err != nil {
		return nil, fmt.Errorf("%s: its answer: %w", what, err)
	}
	return raw, nil
}

// activeCharlyBinary returns the path of the running charly executable (regular file, absolute).
func activeCharlyBinary() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve active Charly executable: %w", err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve active Charly executable path: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat active Charly executable %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("active Charly executable %s is not a regular file", path)
	}
	return path, nil
}

// hostReportRow answers the `report` host row: an event of the call a plugin serves goes to the invocation log
// (D-PROTO-10).
func hostReportRow(_ context.Context, payload, _ []byte) error {
	line, err := reportLine(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(invocationLog{}, line)
	return err
}

// reportLine is an event as the invocation log shows it: the node it is about, the activity, how far it is, and
// the message.
func reportLine(payload []byte) (string, error) {
	var e spec.Event
	if err := climodel.DecodeGeneratedJSON("#Event", payload, &e); err != nil {
		return "", callerror.Errorf("invalid", "report: %s", err)
	}
	line := string(e.Activity)
	if e.Identity != "" {
		line = string(e.Identity) + ": " + line
	}
	var done struct {
		Progress *float64 `json:"progress"`
	}
	if err := json.Unmarshal(payload, &done); err != nil {
		return "", err
	}
	if done.Progress != nil {
		line += fmt.Sprintf(" %.0f%%", *done.Progress*100)
	}
	return line + ": " + string(e.Message), nil
}

// hostAuditRow answers the `audit` host row: it appends one audit record to the state root's
// audit log (D-AUDIT), keyed by the call id of the call it serves.
func hostAuditRow(_ context.Context, payload, headerJSON []byte) error {
	var h struct {
		CallID string `json:"call_id"`
	}
	if len(headerJSON) > 0 {
		_ = json.Unmarshal(headerJSON, &h)
	}
	if h.CallID == "" {
		return callerror.Errorf("invalid", "audit: the call header carries no call_id")
	}
	var in spec.AuditInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return callerror.Errorf("invalid", "audit: %s", err)
	}
	app, err := auditkit.OpenDefault()
	if err != nil {
		return fmt.Errorf("audit: open the audit log: %w", err)
	}
	return app.Append(h.CallID, in.Event)
}

// hostProjectRow answers the `project` host row: the resolved value of a node of the call's project, for the
// plugin that serves the call (D-PROTO-12). A call made while the project is being validated has none yet.
func hostProjectRow(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
	var h spec.CallHeader
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return nil, callerror.Errorf("invalid", "project: %s", err)
	}
	rec, ok := hostCoreCallByID(string(h.CallID))
	if !ok {
		return nil, callerror.Errorf("denied", "project: call %q is not a core-issued call (D-PROTO-12)", h.CallID)
	}
	caller := hostCallerFrom(ctx)
	if caller == "" || !hostCallerProvides(caller, rec.Key) {
		return nil, callerror.Errorf("denied", "project: caller %q does not serve the call's key %s", caller, rec.Key)
	}
	var in spec.ProjectInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, callerror.Errorf("invalid", "project: %s", err)
	}
	project, err := projectOfCall("project")
	if err != nil {
		return nil, err
	}
	value, err := project.value(ctx, in.Identity)
	if err != nil {
		return nil, fmt.Errorf("project: %w", err)
	}
	return json.Marshal(value)
}
