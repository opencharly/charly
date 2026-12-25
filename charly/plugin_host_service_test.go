package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/exec"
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
	deadline  time.Time
	call      hostCoreCall // core's record of the call while it is served
}

func (c *relayFakeClient) Resolve(ctx context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	c.gotHeader = in.GetHeaderJson()
	c.deadline, _ = ctx.Deadline()
	var header spec.CallHeader
	if err := json.Unmarshal(c.gotHeader, &header); err != nil {
		return nil, err
	}
	c.call, _ = hostCoreCallByID(string(header.CallID))
	raw, _ := json.Marshal(map[string]any{"value": map[string]any{"ok": true}, "digest": "sha256:" + strings.Repeat("0", 64)})
	return &pb.ResolveOutput{Resolve: raw}, nil
}

// TestRelayHostRowAuthorizesAndForwards pins core's host relay end to end: the authorizer
// runs on the caller's request, a permitted kind method of a node in the call's project is sent to
// the key's owner as a call of its own, for which the owner may ask core in turn, and a denied request never reaches the owner.
func TestRelayHostRowAuthorizesAndForwards(t *testing.T) {
	fc := &relayFakeClient{}
	web := inUse(t).named["web"]
	running(t, web.Plugin.Key, fc, "kind:candy", "resolve")
	payload, _ := json.Marshal(map[string]any{"identity": "web", "body": map[string]any{}, "reference": map[string]any{}})
	header := []byte(`{"call_id":"c1","key":"kind:candy","project":"proj"}`)
	ctx := withHostCaller(context.Background(), "plugin-record")
	call, end := context.WithTimeout(t.Context(), time.Minute)
	defer end()
	recordCoreCall("c1", hostCoreCall{Key: "kind:candy", Project: "proj", Identity: "web", Context: call})
	hostAuthMu.Lock()
	hostCallerCaps["plugin-record"] = map[string]bool{"kind:candy": true}
	hostAuthMu.Unlock()
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c1")
		delete(hostCallerCaps, "plugin-record")
		hostAuthMu.Unlock()
	})

	if _, err := relayHostRow(ctx, "resolve", "kind:candy", payload, header); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("denied request: err = %v, want denied", err)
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

	out, err := relayHostRow(ctx, "resolve", "kind:candy", payload, header)
	if err != nil {
		t.Fatalf("permitted relay: %v", err)
	}
	var got spec.ResolveOutput
	if err := json.Unmarshal(out, &got); err != nil || got.Value["ok"] != true {
		t.Fatalf("reply = %s err=%v, want the owner's value", out, err)
	}
	if left := time.Until(fc.deadline); left <= 0 || left > time.Minute {
		t.Errorf("the owner has %s, want what is left of the call it is asked for", left)
	}
	if fc.call.Context.Err() == nil {
		t.Error("core's record of the call lasts longer than the call")
	}
	if fc.call.Key != "kind:candy" || fc.call.Identity != "web" || strings.Contains(string(fc.gotHeader), `"c1"`) {
		t.Errorf("the owner serves %+v by the header %s, want a call of its own about web", fc.call, fc.gotHeader)
	}
}

// TestHostCallScopeOwnsDeploymentKind drives the real ScopeFor wiring over statestore: the plugin
// that serves the deployment can get/put/commit its state, while another plugin is answered
// PermissionDenied (D-PROTO-12).
func TestHostCallScopeOwnsDeploymentKind(t *testing.T) {
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-state")
		delete(hostCallerAPIs, "plugin-substrate")
		delete(hostCallerCaps, "plugin-substrate")
		delete(hostCallerAPIs, "plugin-other")
		delete(hostCallerCaps, "plugin-other")
		delete(hostDeploymentOwner, "scope-proj")
		hostAuthMu.Unlock()
	})
	recordDeploymentOwners("scope-proj", map[string]string{"app": "plugin-substrate"})
	recordCoreCall("c-state", hostCoreCall{Key: "kind:pod", Project: "scope-proj", Identity: "app", Context: t.Context()})
	callHeader := []byte(`{"call_id":"c-state","key":"kind:pod","project":"scope-proj"}`)
	knowCaller(t, servingPlugin{Key: "plugin-substrate", Provide: []spec.Key{"kind:pod"}})
	// A plugin outside the first-party set may serve the same word, below its namespace (D-PLUG-7).
	knowCaller(t, servingPlugin{Key: "plugin-other", Provide: []spec.Key{"kind:pod"}})

	st, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatalf("statestore.Open: %v", err)
	}
	newServer := func(caller string) *hostsvc.Server {
		return &hostsvc.Server{
			Store: func() (*statestore.Store, error) { return st, nil },
			ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
				return hostCallScope(withHostCaller(ctx, caller), headerJSON)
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
	commitBody, _ := json.Marshal(spec.CommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}})
	if out, err := owner.Commit(context.Background(), &pb.CommitInput{Commit: commitBody, HeaderJson: callHeader}); err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("owner commit: out=%+v err=%v", out, err)
	}

	// Another plugin with a `pod` of its own does not serve this deployment, and is denied on all three rows.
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

// scopeHost is the host service of one caller behind gRPC over an in-memory connection, whose ScopeFor is core's
// hostCallScope, so the header on the wire is the only source of the call's identity (D-PROTO-12).
func scopeHost(t *testing.T, st *statestore.Store, caller string) *sdk.Executor {
	t.Helper()
	return sdk.NewInProcExecutor(overSocket(t, &hostsvc.Server{
		Store: func() (*statestore.Store, error) { return st, nil },
		ScopeFor: func(ctx context.Context, headerJSON []byte) *statestore.Scope {
			return hostCallScope(withHostCaller(ctx, caller), headerJSON)
		},
	}), "app")
}

// TestHostStoreRowsOverHostSocketCarryCallHeader drives get, put and commit through gRPC over an in-memory
// connection: the owner's HeaderJson authorizes its deployment state and another plugin
// carrying the same header is denied (D-PROTO-12).
func TestHostStoreRowsOverHostSocketCarryCallHeader(t *testing.T) {
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-sock")
		delete(hostCallerAPIs, "plugin-owner")
		delete(hostCallerCaps, "plugin-owner")
		delete(hostCallerAPIs, "plugin-other-sock")
		delete(hostCallerCaps, "plugin-other-sock")
		delete(hostDeploymentOwner, "sock-proj")
		hostAuthMu.Unlock()
	})
	recordDeploymentOwners("sock-proj", map[string]string{"app": "plugin-owner"})
	recordCoreCall("c-sock", hostCoreCall{Key: "kind:pod", Project: "sock-proj", Identity: "app", Context: t.Context()})
	knowCaller(t, servingPlugin{Key: "plugin-owner", Provide: []spec.Key{"kind:pod"}})
	knowCaller(t, servingPlugin{Key: "plugin-other-sock", Provide: []spec.Key{"kind:vm"}})

	st, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatalf("statestore.Open: %v", err)
	}
	owner, other := scopeHost(t, st, "plugin-owner"), scopeHost(t, st, "plugin-other-sock")
	ctx := exec.ContextWithCallHeader(context.Background(), exec.CallHeader{
		CallID: "c-sock", Key: "kind:pod", Project: "sock-proj",
	})
	key := spec.StateKey{Identity: "app", Name: "binding"}
	value := spec.Opaque{"phase": "ready"}
	putIn := spec.PutInputWire{State: &value, Key: key}
	getKey := spec.StoreKeyWire{State: &key}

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
	if err := owner.Commit(ctx, spec.CommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}}); err != nil {
		t.Fatalf("owner commit over host socket: %v", err)
	}

	_, gerr := other.Get(ctx, getKey)
	_, perr := other.Put(ctx, putIn)
	cerr := other.Commit(ctx, spec.CommitInput{Identity: "app", Revision: rev, Record: []spec.StateRecord{}})
	for name, e := range map[string]error{"get": gerr, "put": perr, "commit": cerr} {
		if status.Code(e) != codes.PermissionDenied {
			t.Errorf("other %s: err=%v, want PermissionDenied", name, e)
		}
	}
}

// TestAReportedEventIsShown: an event a plugin reports says what it is about and how far it is, and one the
// contract refuses is answered as an error (D-PROTO-6, D-PROTO-10).
func TestAReportedEventIsShown(t *testing.T) {
	id := strings.Repeat("0", 32)
	for payload, want := range map[string]string{
		`{"call_id":"` + id + `","activity":"build","message":"layer 3 of 4","identity":"web","progress":0.75}`: "web: build 75%: layer 3 of 4",
		`{"call_id":"` + id + `","activity":"build","message":"begun","progress":0}`:                            "build 0%: begun",
		`{"call_id":"` + id + `","activity":"build","message":"begun"}`:                                         "build: begun",
	} {
		if got, err := reportLine([]byte(payload)); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", payload, got, err, want)
		}
	}
	for _, payload := range []string{`{}`, `{"call_id":"` + id + `","activity":"build","message":"m","progress":2}`} {
		if _, err := reportLine([]byte(payload)); err == nil {
			t.Errorf("%s is shown", payload)
		}
	}
}

// TestAnAuditRecordNeedsTheCallItIsAbout (D-PROTO-12): a call id core did not issue, or one of a call that another
// plugin serves, leaves no record.
func TestAnAuditRecordNeedsTheCallItIsAbout(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	recordCoreCall("c-audit", hostCoreCall{Key: "kind:pod", Project: "proj", Identity: "app", Context: t.Context()})
	t.Cleanup(func() { forgetCoreCall("c-audit") })
	knowCaller(t, servingPlugin{Key: "audits@v1", Provide: []spec.Key{"kind:pod"}})
	knowCaller(t, servingPlugin{Key: "other@v1", Provide: []spec.Key{"kind:vm"}})
	event := []byte(`{"event":{"at":"2030-01-01T00:00:00Z","event":"mutation","outcome":"ok","identity":"app"}}`)
	for name, tc := range map[string]struct {
		caller, call string
		denied       bool
	}{
		"its call":                {"audits@v1", "c-audit", false},
		"an invented call":        {"audits@v1", "c-invented", true},
		"another plugin's call":   {"other@v1", "c-audit", true},
		"a caller core knows not": {"", "c-audit", true},
	} {
		err := hostAuditRow(withHostCaller(t.Context(), tc.caller), event, []byte(`{"call_id":"`+tc.call+`"}`))
		if denied := status.Code(err) == codes.PermissionDenied; denied != tc.denied || !tc.denied && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		report := []byte(`{"call_id":"` + strings.Repeat("0", 32) + `","activity":"build","message":"m"}`)
		err = hostReportRow(withHostCaller(t.Context(), tc.caller), report, []byte(`{"call_id":"`+tc.call+`"}`))
		if denied := status.Code(err) == codes.PermissionDenied; denied != tc.denied || !tc.denied && err != nil {
			t.Errorf("a report about %s: %v", name, err)
		}
	}
}
