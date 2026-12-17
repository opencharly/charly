package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"github.com/opencharly/spec/transport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// relayFakeClient answers the `resolve` row and records the header it received.
type relayFakeClient struct {
	pb.CharlyClient
	gotHeader []byte
}

func (c *relayFakeClient) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	c.gotHeader = in.GetHeaderJson()
	raw, _ := json.Marshal(map[string]any{"value": map[string]any{"ok": true}, "digest": "sha256:" + strings.Repeat("0", 64)})
	return &pb.ResolveOutput{Resolve: raw}, nil
}

// TestRelayHostRowAuthorizesAndForwards pins core's host relay end to end: the D-ROLE-7 authorizer
// runs on the caller's request, a permitted kind method of a node in the call's project is sent to
// the key's owner with the caller's header, and a denied request never reaches the owner.
func TestRelayHostRowAuthorizesAndForwards(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	fc := &relayFakeClient{}
	if err := providerRegistry.register(&inprocProvider{capMeta: capMeta{class: ClassKind, word: "relaytest"}, client: fc}, "test:relay"); err != nil {
		t.Fatalf("register fake provider: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{"identity": "web", "body": map[string]any{}, "reference": map[string]any{}})
	header := []byte(`{"call_id":"c1","key":"kind:relaytest","project":"proj"}`)
	ctx := withHostCaller(context.Background(), "plugin-record")
	recordCoreCall("c1", "kind:relaytest", "proj", "web")
	hostAuthMu.Lock()
	hostCallerCaps["plugin-record"] = map[string]bool{"kind:relaytest": true}
	hostAuthMu.Unlock()
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c1")
		delete(hostCallerCaps, "plugin-record")
		delete(hostCallerPlugins, "plugin-record")
		hostAuthMu.Unlock()
	})

	if _, err := relayHostRow(ctx, "resolve", "kind:relaytest", payload, header); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("denied request: err = %v, want a D-ROLE-7 denial", err)
	}
	if fc.gotHeader != nil {
		t.Fatal("a denied request reached the owner")
	}

	recordProjectNodes("proj", map[string]bool{"web": true})
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostProjectNodes, "proj")
		hostAuthMu.Unlock()
	})

	out, err := relayHostRow(ctx, "resolve", "kind:relaytest", payload, header)
	if err != nil {
		t.Fatalf("permitted relay: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil || got["ok"] != true {
		t.Fatalf("reply = %s err=%v, want the owner's value", out, err)
	}
	if string(fc.gotHeader) != string(header) {
		t.Fatalf("owner got header %s, want the caller's header %s", fc.gotHeader, header)
	}
}

// TestHostCallScopeOwnsDeploymentKind drives the real ScopeFor wiring over statestore: the plugin
// whose candy provides the deployment's kind can get/put/commit its state, while another plugin
// is answered PermissionDenied (D-PROTO-12, DESIGN §4.6).
func TestHostCallScopeOwnsDeploymentKind(t *testing.T) {
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-state")
		delete(hostCallerAPIs, "plugin-substrate")
		delete(hostCallerCaps, "plugin-substrate")
		delete(hostCallerPlugins, "plugin-substrate")
		delete(hostCallerAPIs, "plugin-other")
		delete(hostCallerCaps, "plugin-other")
		delete(hostCallerPlugins, "plugin-other")
		delete(hostProjectDeployKind, "scope-proj")
		hostAuthMu.Unlock()
	})
	recordProjectDeployKinds("scope-proj", map[string]string{"app": "pod"})
	recordCoreCall("c-state", "kind:pod", "scope-proj", "app")
	callHeader := []byte(`{"call_id":"c-state","key":"kind:pod","project":"scope-proj"}`)
	recordPluginCandyAPIs("plugin-substrate", testCandy("substrate",
		spec.CandyModel{}, spec.CandyView{IsPlugin: true, PluginProviders: []string{"kind:pod"}}))
	recordPluginCandyAPIs("plugin-other", testCandy("other",
		spec.CandyModel{}, spec.CandyView{IsPlugin: true, PluginProviders: []string{"kind:vm"}}))

	st, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatalf("statestore.Open: %v", err)
	}
	newServer := func(caller string) *hostsvc.Server {
		return &hostsvc.Server{
			Store: st,
			ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
				return hostCallScope(caller, ctx, headerJSON)
			},
		}
	}
	key := spec.StateKey{Identity: "app", Name: "binding"}
	value := spec.Opaque{"phase": "ready"}
	putBody, _ := json.Marshal(spec.PutInputWire{State: &value, Key: key})
	getBody, _ := json.Marshal(spec.StoreKeyWire{State: &key})

	// The owning plugin can put, get and commit its deployment's state.
	owner := newServer("plugin-substrate")
	if out, err := owner.Put(context.Background(), &pb.PutInput{Put: putBody, HeaderJson: callHeader}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner put: out=%+v err=%v", out, err)
	}
	if out, err := owner.Get(context.Background(), &pb.GetInput{Get: getBody, HeaderJson: callHeader}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner get: out=%+v err=%v", out, err)
	}
	rev, err := st.Revision("app")
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	commitBody, _ := json.Marshal(spec.StateCommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}})
	if out, err := owner.Commit(context.Background(), &pb.CommitInput{Commit: commitBody, HeaderJson: callHeader}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner commit: out=%+v err=%v", out, err)
	}

	// Another plugin that does not own kind:pod is denied on all three rows.
	other := newServer("plugin-other")
	_, gerr := other.Get(context.Background(), &pb.GetInput{Get: getBody, HeaderJson: callHeader})
	_, perr := other.Put(context.Background(), &pb.PutInput{Put: putBody, HeaderJson: callHeader})
	_, cerr := other.Commit(context.Background(), &pb.CommitInput{Commit: commitBody, HeaderJson: callHeader})
	for name, e := range map[string]error{"get": gerr, "put": perr, "commit": cerr} {
		if status.Code(e) != codes.PermissionDenied {
			t.Errorf("other %s: err=%v, want PermissionDenied", name, e)
		}
	}
}

// startScopeHostSocket serves a hostsvc.Server over a real Unix-socket gRPC server whose
// ScopeFor uses core's hostCallScope, so a request's wire HeaderJson is the only source of the
// call identity (D-PROTO-12).
func startScopeHostSocket(t *testing.T, st *statestore.Store, caller string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "chrt-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	path := filepath.Join(dir, "host.sock")
	lis, err := net.Listen("unix", path)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, &hostsvc.Server{
		Store: st,
		ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
			return hostCallScope(caller, ctx, headerJSON)
		},
	})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = os.RemoveAll(dir)
	})
	return path
}

// TestHostStoreRowsOverHostSocketCarryCallHeader drives get, put and commit through the real
// gRPC host socket: the owner's HeaderJson authorizes its deployment state and another plugin
// carrying the same header is denied (D-PROTO-12, DESIGN §4.6).
func TestHostStoreRowsOverHostSocketCarryCallHeader(t *testing.T) {
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-sock")
		delete(hostCallerAPIs, "plugin-owner")
		delete(hostCallerCaps, "plugin-owner")
		delete(hostCallerPlugins, "plugin-owner")
		delete(hostCallerAPIs, "plugin-other-sock")
		delete(hostCallerCaps, "plugin-other-sock")
		delete(hostCallerPlugins, "plugin-other-sock")
		delete(hostProjectDeployKind, "sock-proj")
		hostAuthMu.Unlock()
	})
	recordProjectDeployKinds("sock-proj", map[string]string{"app": "pod"})
	recordCoreCall("c-sock", "kind:pod", "sock-proj", "app")
	recordPluginCandyAPIs("plugin-owner", testCandy("owner",
		spec.CandyModel{}, spec.CandyView{IsPlugin: true, PluginProviders: []string{"kind:pod"}}))
	recordPluginCandyAPIs("plugin-other-sock", testCandy("other",
		spec.CandyModel{}, spec.CandyView{IsPlugin: true, PluginProviders: []string{"kind:vm"}}))

	st, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatalf("statestore.Open: %v", err)
	}
	ownerSock := startScopeHostSocket(t, st, "plugin-owner")
	otherSock := startScopeHostSocket(t, st, "plugin-other-sock")
	ctx := exec.ContextWithCallHeader(context.Background(), exec.CallHeader{
		CallID: "c-sock", Key: "kind:pod", Project: "sock-proj",
	})
	key := spec.StateKey{Identity: "app", Name: "binding"}
	value := spec.Opaque{"phase": "ready"}
	putIn := spec.PutInputWire{State: &value, Key: key}
	getKey := spec.StoreKeyWire{State: &key}

	t.Setenv(transport.HostSocketEnv, ownerSock)
	owner, err := sdk.ExecutorFromHost("app")
	if err != nil {
		t.Fatalf("owner ExecutorFromHost: %v", err)
	}
	if _, err := owner.Put(ctx, putIn); err != nil {
		t.Fatalf("owner put over host socket: %v", err)
	}
	got, err := owner.Get(ctx, getKey)
	if err != nil {
		t.Fatalf("owner get over host socket: %v", err)
	}
	if got.State == nil || (*got.State)["phase"] != "ready" {
		t.Fatalf("owner get = %+v, want phase ready", got)
	}
	rev, err := st.Revision("app")
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if err := owner.Commit(ctx, spec.StateCommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}}); err != nil {
		t.Fatalf("owner commit over host socket: %v", err)
	}

	t.Setenv(transport.HostSocketEnv, otherSock)
	other, err := sdk.ExecutorFromHost("app")
	if err != nil {
		t.Fatalf("other ExecutorFromHost: %v", err)
	}
	_, gerr := other.Get(ctx, getKey)
	_, perr := other.Put(ctx, putIn)
	cerr := other.Commit(ctx, spec.StateCommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}})
	for name, e := range map[string]error{"get": gerr, "put": perr, "commit": cerr} {
		if status.Code(e) != codes.PermissionDenied {
			t.Errorf("other %s: err=%v, want PermissionDenied", name, e)
		}
	}
}
