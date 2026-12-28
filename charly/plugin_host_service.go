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
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

var (
	hostVenuesOnce sync.Once
	hostVenuesInst *hostsvc.Venues
)

// hostVenues is the process-wide identity → live venue executor registry.
func hostVenues() *hostsvc.Venues {
	hostVenuesOnce.Do(func() { hostVenuesInst = hostsvc.NewVenues() })
	return hostVenuesInst
}

// hostStateStore is the store of the deployments' state, below the state root, with the content store of the cache
// root (D-STORE-3). Both are opened at the first request for one.
var hostStateStore = sync.OnceValues(openHostStore)

func openHostStore() (*statestore.Store, error) {
	state, err := statestore.OpenDefault()
	if err != nil {
		return nil, err
	}
	content, err := storekit.Open()
	return withContentStore(state, content, err), nil
}

// withContentStore attaches the content store. State and records are served also when it did not open, with err.
func withContentStore(state *statestore.Store, content *storekit.Store, err error) *statestore.Store {
	if err != nil {
		return state.WithContent(closedContentStore{fmt.Errorf("%w: %w", statestore.ErrContentUnavailable, err)})
	}
	return state.WithContent(heldContent{content})
}

// closedContentStore answers every request with why the store did not open.
type closedContentStore struct{ err error }

func (s closedContentStore) PutBlob([]byte) (string, error)  { return "", s.err }
func (s closedContentStore) ReadBlob(string) ([]byte, error) { return nil, s.err }

// coreHostServerFor is the host service of one plugin. Core knows by it who calls (D-PROTO-12).
func coreHostServerFor(caller string) *hostsvc.Server {
	by := func(ctx context.Context) context.Context { return withHostCaller(ctx, caller) }
	return &hostsvc.Server{
		Venues: hostVenues(),
		Store:  hostStateStore,
		ExecCall: func(ctx context.Context, identity spec.Ref, headerJSON []byte) (context.Context, spec.Ref, error) {
			return hostExecCall(by(ctx), identity, headerJSON)
		},
		ScopeFor: func(ctx context.Context, row string, headerJSON []byte) *statestore.Scope {
			return hostCallScope(by(ctx), row, headerJSON)
		},
		OnSecret: func(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error) {
			return hostSecretRow(by(ctx), name, headerJSON)
		},
		OnPutSecret: func(ctx context.Context, name spec.Name, value spec.Base64, headerJSON []byte) (spec.Digest, error) {
			return hostPutSecret(by(ctx), name, value, headerJSON)
		},
		OnListSecret: func(ctx context.Context, headerJSON []byte) ([]spec.Name, error) {
			return hostListSecrets(by(ctx), headerJSON)
		},
		OnDeleteSecret: func(ctx context.Context, name spec.Name, headerJSON []byte) error {
			return hostDeleteSecret(by(ctx), name, headerJSON)
		},
		OnConfig: func(ctx context.Context, headerJSON []byte) (spec.Opaque, error) {
			return hostConfigRow(by(ctx), headerJSON)
		},
		OnDocument: func(ctx context.Context, headerJSON []byte) ([]spec.DocumentReport, error) {
			return hostDocumentRow(by(ctx), headerJSON)
		},
		OnRun: func(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
			return hostRunRow(by(ctx), key, payload, headerJSON, term)
		},
		OnCommand: func(ctx context.Context, headerJSON []byte) ([]spec.CommandReport, error) {
			return hostCommandRow(by(ctx), headerJSON)
		},
		OnNode: func(ctx context.Context, key spec.NodeKey, headerJSON []byte) (spec.NodeSet, error) {
			return hostNodeRow(by(ctx), key, headerJSON)
		},
		OnRelease: func(ctx context.Context, repo spec.Repo, headerJSON []byte) (spec.Release, error) {
			return hostReleaseRow(by(ctx), repo, headerJSON)
		},
		OnHostPath: func(ctx context.Context, path spec.HostPath, headerJSON []byte) (spec.Directory, error) {
			return hostPathRow(by(ctx), path, headerJSON)
		},
		OnGetLocalDocument: func(ctx context.Context, headerJSON []byte) (spec.LocalDocument, error) {
			return hostGetLocalDocument(by(ctx), headerJSON)
		},
		OnPutLocalDocument: func(ctx context.Context, doc spec.LocalDocument, headerJSON []byte) (spec.Digest, error) {
			return hostPutLocalDocument(by(ctx), doc, headerJSON)
		},
		OnArtifact: func(ctx context.Context, digest spec.Digest, headerJSON []byte) (spec.Directory, error) {
			return hostArtifactRow(by(ctx), digest, headerJSON)
		},
		OnPutArtifact: func(ctx context.Context, dir spec.Directory, headerJSON []byte) (spec.Digest, error) {
			return hostPutArtifact(by(ctx), dir, headerJSON)
		},
		OnPluginPackage: func(ctx context.Context, headerJSON []byte) (spec.PluginPackageSet, error) {
			return hostPluginPackageRow(by(ctx), headerJSON)
		},
		Relay: func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
			return relayHostRow(by(ctx), row, key, payload, headerJSON)
		},
		OnProject: func(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
			return hostProjectRow(by(ctx), payload, headerJSON)
		},
		OnClosure: func(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
			return hostClosureRow(by(ctx), payload, headerJSON)
		},
		OnReport: func(ctx context.Context, payload, headerJSON []byte) error {
			return hostReportRow(by(ctx), payload, headerJSON)
		},
		OnAudit: func(ctx context.Context, payload, headerJSON []byte) error {
			return hostAuditRow(by(ctx), payload, headerJSON)
		},
		OnLog: func(ctx context.Context, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error) {
			return hostLogRow(by(ctx), key, payload, headerJSON, send)
		},
		OnChange: func(ctx context.Context, method, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error) {
			return hostChangeRow(by(ctx), method, key, payload, headerJSON, send)
		},
		OnCopy: func(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
			return hostCopyRow(by(ctx), key, payload, headerJSON, term)
		},
		OnConsole: func(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
			return hostConsoleRow(by(ctx), key, payload, headerJSON, term)
		},
	}
}

// relayHostRow answers a row that a plugin sent for the key of another one (D-ROLE-3). The call of an api goes to its
// owner, as a call of its own: its header is new, and it ends no later than the caller's. A request about a node never
// goes on as the plugin wrote it, because core derives what the owner gets (D-ROLE-7). Core does it for the methods that
// only read a deployment and for `build`, and answers `unavailable` for every other one.
func relayHostRow(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
	call, err := authorizeHostRow(ctx, row, key, headerJSON, payload)
	if err != nil {
		return nil, err
	}
	role, word, _ := strings.Cut(key, ":")
	switch {
	case role == string(ClassKind) && (row == opStatus || row == opVenue):
		return askDriver(ctx, call, row)
	case role == string(ClassKind) && row == opBuild:
		return hostBuildRow(ctx, call, payload)
	case role != string(ClassAPI):
		return nil, callerror.Errorf("unavailable", "%s %s: no stage of core runs it", row, key)
	}
	ctx, end := call.within(ctx)
	defer end()
	owner, err := projectOf(ctx).serves(call.Caller, spec.Key(key))
	if err != nil {
		return nil, callerror.Errorf("unmet", "%s %s", key, err)
	}
	prov, err := providerIn(ctx, owner, ClassAPI, word)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	return callServing(ctx, hostCoreCall{Serves: &call}, prov, row, "", payload)
}

// callProviderRow sends one row to the plugin that serves its key, with the header as it is. The request and the
// answer are what the method table says, and those of an api what its owner's module says, whoever wrote them (D-PROTO-6).
func callProviderRow(ctx context.Context, prov provider, row string, payload, headerJSON []byte) ([]byte, error) {
	return callProviderRowSend(ctx, prov, row, payload, headerJSON, nil)
}

// callProviderRowSend is callProviderRow with send: the arms of a streaming row (`realize`, `capture`, `restore`) go
// to send as they come (D-PROTO-10); send may be nil.
func callProviderRowSend(ctx context.Context, prov provider, row string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error) {
	what := row + " " + string(prov.key) + " of plugin " + prov.plugin
	if !prov.serves(row) {
		return nil, fmt.Errorf("%s: the plugin serves no such method", what)
	}
	if err := hostsvc.CheckInput(row, payload); err != nil {
		return nil, fmt.Errorf("%s: its request: %w", what, err)
	}
	method := "" // of the api a call is for
	if row == opCall {
		var err error
		if method, err = prov.api(projectOf(ctx)).check(prov.key, apiRequest, payload); err != nil {
			return nil, fmt.Errorf("%s: its request: %w", what, err)
		}
	}
	var node struct {
		Identity spec.Ref `json:"identity"`
	}
	_ = json.Unmarshal(payload, &node) // the payload of most rows names no node
	var raw json.RawMessage
	var err error
	switch row {
	case opRealize, opCapture, opRestore:
		raw, err = invokeRowStream(prov.callContext(ctx, node.Identity), prov.client, row, payload, headerJSON, send)
	default:
		raw, err = invokeRowRaw(prov.callContext(ctx, node.Identity), prov.client, row, payload, headerJSON)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if row == opRun { // its answer is the exit status, which runTerminalRow has read from the stream
		return nil, nil
	}
	if err := hostsvc.CheckOutput(row, raw); err != nil {
		return nil, fmt.Errorf("%s: its answer: %w", what, err)
	}
	if row == opCall {
		if err := prov.api(projectOf(ctx)).checkReply(prov.key, method, raw); err != nil {
			return nil, fmt.Errorf("%s: its answer: %w", what, err)
		}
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
func hostReportRow(ctx context.Context, payload, headerJSON []byte) error {
	call, err := servedCall(ctx, "report", headerJSON)
	if err != nil {
		return err
	}
	if err := call.permit("report", spec.MethodPermits["report"], ""); err != nil {
		return err
	}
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

// hostAuditRow answers the `audit` host row: it appends one record to the audit log below the state root
// (D-AUDIT-1), under the call id of the call the plugin serves.
func hostAuditRow(ctx context.Context, payload, headerJSON []byte) error {
	call, err := servedCall(ctx, "audit", headerJSON)
	if err != nil {
		return err
	}
	if err := call.permit("audit", spec.MethodPermits["audit"], ""); err != nil {
		return err
	}
	var in spec.AuditInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return callerror.Errorf("invalid", "audit: %s", err)
	}
	app, err := auditkit.OpenDefault()
	if err != nil {
		return fmt.Errorf("audit: open the audit log: %w", err)
	}
	return app.Append(call.ID, in.Event)
}

// hostProjectRow answers the `project` host row: the resolved value of a node of the call, for the
// plugin that serves the call (D-PROTO-12). A call made while the project is being validated has none yet, and one
// made while a node is being resolved gets none: the request of `resolve` carries the values of the nodes it
// references, and nodes that waited for each other's would never have one.
func hostProjectRow(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
	call, err := servedCall(ctx, "project", headerJSON)
	if err != nil {
		return nil, err
	}
	if whileResolving(call.Context) {
		return nil, callerror.Errorf("unmet", "project: a node is being resolved, and the request of `resolve` holds the values it may use")
	}
	if len(loadsInValidation(call.Context)) > 0 {
		return nil, callerror.Errorf("unmet", "project: no node has a value while nodes are validated (D-ROLE-8)")
	}
	ctx, end := call.within(ctx)
	defer end()
	var in spec.ProjectInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, callerror.Errorf("invalid", "project: %s", err)
	}
	load, n, err := call.node("project", in.Identity)
	if err != nil {
		return nil, err
	}
	if n == nil {
		_, err = load.value(ctx, in.Identity) // it names the nearest one
		return nil, callerror.Errorf("denied", "project: %s", err)
	}
	if err := call.permit("project", spec.MethodPermits["project"], in.Identity); err != nil {
		return nil, err
	}
	value, err := load.value(ctx, in.Identity)
	if err != nil {
		return nil, fmt.Errorf("project: %w", err)
	}
	return json.Marshal(value)
}
