package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"google.golang.org/grpc"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/auditkit"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"github.com/opencharly/spec/storeroot"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// plugin_host_service.go — the host service core serves to plugins (DESIGN §4.6, D-PROTO-1,
// D-PROTO-12, D-PROTO-13). internal/hostsvc answers the host rows (exec, get, put, project,
// report, commit, audit) and forwards every other row to the key's owner; this file wires core's
// pieces into it: the venue registry the dispatch binds live executors under, the state store, and
// the relay over core's provider registry.
//
// A compiled-in plugin reaches it in-proc (sdk.ContextWithExecutor with sdk.NewInProcExecutor over
// hostsvc.NewInProcClient). An out-of-process plugin receives CHARLY_HOST_SOCKET when core starts
// it and dials it with transport.HostClient (D-PROTO-2).

// maxReverseChannelMsgBytes is the max gRPC message size for the host service transport: whole-file
// payloads (a charly binary, a check artifact) exceed gRPC's 4 MiB default.
const maxReverseChannelMsgBytes = 512 << 20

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
			hostStoreInst = bindHostContentStore(st, storekit.OpenStore)
		}
	})
	return hostStoreInst
}

// bindHostContentStore attaches the existing image content store without making
// deployment state or plugin records depend on the cache being available.
func bindHostContentStore(state *statestore.Store, open func(string) (*storekit.Store, error)) *statestore.Store {
	content, err := open(storekit.ImageStoreName)
	if err != nil {
		return state.WithContent(failedHostContentStore{err: fmt.Errorf("%w: %w", statestore.ErrContentUnavailable, err)})
	}
	return state.WithContent(content)
}

// failedHostContentStore answers content calls with the original opening error.
type failedHostContentStore struct{ err error }

func (s failedHostContentStore) PutBlob([]byte) (string, error)  { return "", s.err }
func (s failedHostContentStore) ReadBlob(string) ([]byte, error) { return nil, s.err }

// coreHostServer is the ONE host service core serves (in-proc to compiled-in plugins and on each
// out-of-process plugin's socket).
func coreHostServer() *hostsvc.Server {
	hostServerOnce.Do(func() {
		hostServerInst = &hostsvc.Server{
			Venues:      hostVenues(),
			Store:       hostStateStore(),
			ExecAllowed: hostExecAllowed(""),
			ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
				return hostCallScope(hostCallerFrom(ctx), ctx, headerJSON)
			},
			Relay:     relayHostRow,
			OnProject: hostProjectRow,
			OnReport:  hostReportRow,
			OnAudit:   hostAuditRow,
		}
	})
	return hostServerInst
}

// coreHostServerFor returns a host service whose relay runs as the calling plugin caller
// (D-PROTO-12): the per-plugin socket for an out-of-process plugin, or the in-proc call.
func coreHostServerFor(caller string) *hostsvc.Server {
	return &hostsvc.Server{
		Venues:      hostVenues(),
		Store:       hostStateStore(),
		ExecAllowed: hostExecAllowed(caller),
		ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
			return hostCallScope(caller, ctx, headerJSON)
		},
		Relay: func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
			return relayHostRow(withHostCaller(ctx, caller), row, key, payload, headerJSON)
		},
		OnProject: func(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
			return hostProjectRow(withHostCaller(ctx, caller), payload, headerJSON)
		},
		OnReport: hostReportRow,
		OnAudit:  hostAuditRow,
	}
}

// inProcPluginContext returns ctx carrying an in-proc host executor whose calls run as identity:
// the host rows a compiled-in plugin reaches through sdk.ExecutorForInvoke.
func inProcPluginContext(ctx context.Context, identity string) context.Context {
	return sdk.ContextWithExecutor(ctx, sdk.NewInProcExecutor(hostsvc.NewInProcClient(coreHostServer()), identity))
}

// hostInProcCtx returns a context carrying an in-proc host executor for a compiled-in plugin call
// with no venue bound.
func hostInProcCtx() context.Context { return inProcPluginContext(context.Background(), "") }

// relayHostRow forwards a row a plugin sent to its host service to the key's owner: the key is
// "<role>:<word>[:<parent>]" (D-ROLE-6). Core answers the host rows itself; any other key resolves
// in the provider registry and the row is sent to that provider's Charly service with the caller's
// header, preserving call_id (D-PROTO-12).
func relayHostRow(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
	if err := authorizeHostRow(hostCallerFrom(ctx), row, key, headerJSON, payload); err != nil {
		return nil, err
	}
	parts := strings.Split(key, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, fmt.Errorf("relay: key %q is not <role>:<word>[:<parent>]", key)
	}
	class := ProviderClass(parts[0])
	word := parts[1]
	parent := ""
	if len(parts) == 3 {
		parent = parts[2]
	}
	if class == "host" {
		return nil, fmt.Errorf("relay: host row %q is answered by the host service itself", row)
	}
	var prov Provider
	var ok bool
	if parent != "" {
		prov, ok = providerRegistry.resolveIdentity(class, word, parent)
	} else {
		prov, ok = providerRegistry.resolve(class, word)
	}
	if !ok {
		return nil, fmt.Errorf("relay: no provider serves key %q", key)
	}
	return callProviderRow(ctx, prov, key, row, payload, headerJSON)
}

// callProviderRow sends one method-table row straight to prov's Charly service, carrying the
// caller's header unchanged.
func callProviderRow(ctx context.Context, prov Provider, key, row string, payload, headerJSON []byte) ([]byte, error) {
	// Fail fast on a hung plugin-to-plugin call, mirroring the host-to-plugin leaf cap: the
	// caller's context carries no deadline of its own, so a peer that never answers would
	// block this relay forever. The idle guard watches the target's process tree (and the
	// host's children for a compiled-in peer) and uses the step/deploy heavy window for a
	// step or rebuild dispatch.
	class := ProviderClass(strings.SplitN(key, ":", 2)[0])
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		activity := newProviderActivity(prov)
		var cancel context.CancelFunc
		ctx, cancel = idleBoundedContext(ctx, pluginInvokeNoProgressFor(class, row), activity)
		defer cancel()
	}
	var client pb.CharlyClient
	switch p := prov.(type) {
	case *grpcProvider:
		client = p.conn.Charly
	case *inprocProvider:
		client = p.client
	default:
		return nil, fmt.Errorf("relay: provider %s is not on the Charly service", key)
	}
	raw, err := invokeRowRaw(ctx, client, key, row, payload, headerJSON)
	if err != nil {
		return nil, err
	}
	return []byte(raw), nil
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

// startHostSocket serves the host service on a fresh unix socket for one out-of-process plugin
// (D-PROTO-2). The returned stop function ends the server and removes the socket.
func startHostSocket(caller string) (path string, stop func(), err error) {
	runtimeRoot, err := storeroot.Dir(storeroot.RootRuntime)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(runtimeRoot, 0o700); err != nil {
		return "", nil, fmt.Errorf("runtime root %s: %w", runtimeRoot, err)
	}
	dir, err := os.MkdirTemp(runtimeRoot, "charly-host-")
	if err != nil {
		return "", nil, err
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	path = filepath.Join(dir, "host-"+hex.EncodeToString(rnd[:])+".sock")
	lis, err := net.Listen("unix", path)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = lis.Close()
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("host socket %s: %w", path, err)
	}
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, coreHostServerFor(caller))
	go func() { _ = srv.Serve(lis) }()
	stop = func() {
		srv.Stop()
		_ = lis.Close()
		_ = os.RemoveAll(dir)
	}
	return path, stop, nil
}

// hostReportRow answers the `report` host row: events, progress and diagnostics are accepted
// for the invocation (DESIGN §4.6: always permitted).
func hostReportRow(context.Context, []byte, []byte) error { return nil }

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
		return fmt.Errorf("audit: the call header carries no call_id")
	}
	var in spec.AuditAppendInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return fmt.Errorf("audit: decode #AuditAppendInput: %w", err)
	}
	app, err := auditkit.OpenDefault()
	if err != nil {
		return fmt.Errorf("audit: open the audit log: %w", err)
	}
	return app.Append(h.CallID, in.Event)
}

// hostProjectRow answers the `project` host row for a core-issued call: it authorizes the
// request against the call's project (D-PROTO-12, DESIGN §4.6), then answers either the
// materialized project document for the project root directory (the form sdk/loaderkit requests
// through Executor.Project) or the resolved value of a node in that project.
func hostProjectRow(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
	var h struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return nil, fmt.Errorf("project: decode call header: %w", err)
	}
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok || rec.Project == "" {
		return nil, fmt.Errorf("project: call %q is not a core-issued call with a project (D-PROTO-12)", h.CallID)
	}
	caller := hostCallerFrom(ctx)
	if caller == "" || !hostCallerProvides(caller, rec.Key) {
		return nil, fmt.Errorf("project: caller %q does not serve the call's key %s", caller, rec.Key)
	}
	root := hostProjectRoot(rec.Project)
	if root == "" {
		return nil, fmt.Errorf("project: no project root recorded for %s", rec.Project)
	}
	var in struct {
		Identity string `json:"identity"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("project: decode #ProjectInput: %w", err)
	}
	if strings.TrimSpace(in.Identity) == "" {
		return nil, fmt.Errorf("project: #ProjectInput.identity is empty")
	}
	isRoot := false
	if abs, aerr := filepath.Abs(in.Identity); aerr == nil && abs == root {
		isRoot = true
	}
	if !isRoot && !hostNodeInCallProject(rec.Project, in.Identity) {
		return nil, fmt.Errorf("project: node %q is not in the call's project", in.Identity)
	}
	uf, present, err := LoadUnified(root)
	if err != nil {
		return nil, fmt.Errorf("project: load %q: %w", root, err)
	}
	if !present || uf == nil {
		return json.Marshal(spec.Resolved{})
	}
	if !isRoot {
		res, found, nerr := projectNodeResolved(uf, in.Identity)
		if nerr != nil {
			return nil, fmt.Errorf("project: resolve node %q: %w", in.Identity, nerr)
		}
		if !found {
			return nil, fmt.Errorf("project: node %q is not in the project", in.Identity)
		}
		return json.Marshal(res)
	}
	raw, err := requireProjectLoader().MarshalMaterialized(uf)
	if err != nil {
		return nil, fmt.Errorf("project: marshal materialized project: %w", err)
	}
	var value spec.Opaque
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("project: decode materialized project: %w", err)
	}
	digest, err := storekit.DigestOf(raw)
	if err != nil {
		return nil, fmt.Errorf("project: digest materialized project: %w", err)
	}
	return json.Marshal(spec.Resolved{Kind: spec.Word("project"), Digest: spec.Digest(digest), Value: value})
}
