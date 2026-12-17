package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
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
	callCtx := sdk.ContextWithCallHeader(context.Background(),
		[]byte(`{"call_id":"c-state","key":"kind:pod","project":"scope-proj"}`))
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
			Store:    st,
			ScopeFor: func(ctx context.Context) *statestore.Scope { return hostCallScope(caller, ctx) },
		}
	}
	key := spec.StateKey{Identity: "app", Name: "binding"}
	value := spec.Opaque{"phase": "ready"}
	putBody, _ := json.Marshal(spec.PutInputWire{State: &value, Key: key})
	getBody, _ := json.Marshal(spec.StoreKeyWire{State: &key})

	// The owning plugin can put, get and commit its deployment's state.
	owner := newServer("plugin-substrate")
	if out, err := owner.Put(callCtx, &pb.PutInput{Put: putBody}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner put: out=%+v err=%v", out, err)
	}
	if out, err := owner.Get(callCtx, &pb.GetInput{Get: getBody}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner get: out=%+v err=%v", out, err)
	}
	rev, err := st.Revision("app")
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	commitBody, _ := json.Marshal(spec.StateCommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}})
	if out, err := owner.Commit(callCtx, &pb.CommitInput{Commit: commitBody}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner commit: out=%+v err=%v", out, err)
	}

	// Another plugin that does not own kind:pod is denied on all three rows.
	other := newServer("plugin-other")
	_, gerr := other.Get(callCtx, &pb.GetInput{Get: getBody})
	_, perr := other.Put(callCtx, &pb.PutInput{Put: putBody})
	_, cerr := other.Commit(callCtx, &pb.CommitInput{Commit: commitBody})
	for name, e := range map[string]error{"get": gerr, "put": perr, "commit": cerr} {
		if status.Code(e) != codes.PermissionDenied {
			t.Errorf("other %s: err=%v, want PermissionDenied", name, e)
		}
	}
}
