package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// apiOwner is the owner of an api. It keeps the header it got, and core's record of the call while it serves it.
type apiOwner struct {
	pb.CharlyClient
	header   spec.CallHeader
	deadline time.Time
	call     hostCoreCall
}

func (o *apiOwner) Call(ctx context.Context, in *pb.CallInput, _ ...grpc.CallOption) (*pb.CallOutput, error) {
	o.deadline, _ = ctx.Deadline()
	if err := json.Unmarshal(in.GetHeaderJson(), &o.header); err != nil {
		return nil, err
	}
	o.call, _ = hostCoreCallByID(string(o.header.CallID))
	return &pb.CallOutput{Call: []byte(`{"reply":{"load":{}}}`)}, nil
}

// TestTheCallOfAnAPIGoesToItsOwner as a call of its own (D-API-1, D-ROLE-3), when the caller lists the api.
func TestTheCallOfAnAPIGoesToItsOwner(t *testing.T) {
	const caller, serving = "github.com/opencharly/plugin-user@b0", "github.com/opencharly/plugin-build@b0"
	build := builtinCommand("build")
	build.Tree = oneDocument("build:\n  module: example.com/build\n  provide: {subcommand: {build: {}}, api: {image_load: {}}}\n")
	project, err := builtinsAlone([]builtinPlugin{build, builtinCommand("user")})
	if err != nil {
		t.Fatal(err)
	}
	was := thisProject
	thisProject = func() (*projectRegistry, error) { return project, nil }
	t.Cleanup(func() { thisProject = was })
	const key = spec.Key("api:image_load")
	owner := &apiOwner{}
	runs(t, serving, &pluginInstance{
		client: owner, methods: map[spec.Key][]spec.Word{key: {opCall}},
		api: apiMessagesOf(apiPlugin(serving, "build", `#ImageLoadApi: load: {request: {}, reply: {}}`, key), noProvider),
	})
	knowCaller(t, servingPlugin{Key: caller, Provide: []spec.Key{"subcommand:user"}, APIs: []spec.Word{"image_load"}})
	served, end := context.WithTimeout(t.Context(), time.Minute)
	defer end()
	recordCoreCall("c1", hostCoreCall{Key: "subcommand:user", Method: opRun, Context: served})
	t.Cleanup(func() { forgetCoreCall("c1") })
	ctx, header := withHostCaller(t.Context(), caller), []byte(`{"call_id":"c1","key":"api:image_load"}`)

	out, err := relayHostRow(ctx, opCall, string(key), []byte(`{"request":{"load":{}}}`), header)
	if err != nil || string(out) != `{"reply":{"load":{}}}` {
		t.Fatalf("%s, %v", out, err)
	}
	if left := time.Until(owner.deadline); left <= 0 || left > time.Minute {
		t.Errorf("the owner has %s, want what is left of the call it is asked for", left)
	}
	if owner.call.Context.Err() == nil {
		t.Error("core's record of the call lasts longer than the call")
	}
	if owner.call.Key != string(key) || owner.header.CallID == "c1" || owner.call.Serves == nil || owner.call.Serves.Key != "subcommand:user" {
		t.Errorf("the owner serves %+v by the header %+v, want a call of its own for that of the command", owner.call, owner.header)
	}
	if _, err := relayHostRow(ctx, opCall, "api:absent", []byte(`{"request":{"load":{}}}`), header); status.Code(callerror.Answer(err)) != codes.PermissionDenied {
		t.Errorf("an api the caller does not list: %v", err)
	}
}

// refusingOwner fails the test when a call reaches it.
type refusingOwner struct {
	pb.CharlyClient
	t *testing.T
}

func (o refusingOwner) Resolve(context.Context, *pb.ResolveInput, ...grpc.CallOption) (*pb.ResolveOutput, error) {
	o.t.Error("the request of a plugin reached the owner")
	return nil, nil
}

// TestARequestAboutANodeNeverGoesOn (D-ROLE-7): it holds the node and nothing core derives, about a node of the kind
// it names, and what the owner gets is not what the plugin wrote.
func TestARequestAboutANodeNeverGoesOn(t *testing.T) {
	web := inUse(t).named["web"]
	running(t, web.Plugin.Key, refusingOwner{t: t}, "kind:candy", opResolve)
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:user"}}, "subcommand:user", "")
	for name, c := range map[string]struct {
		row, key, request string
		code              codes.Code
		want              string
	}{
		"right":                           {opResolve, "kind:candy", `{"identity":"web"}`, codes.Unavailable, "no stage of core runs it"},
		"with what core derives":          {opResolve, "kind:candy", `{"identity":"web","body":{}}`, codes.InvalidArgument, "callerRequest.resolve: body: field not allowed"},
		"without a node":                  {opResolve, "kind:candy", `{}`, codes.InvalidArgument, "identity: field is required"},
		"about no node":                   {opResolve, "kind:candy", `{"identity":"absent"}`, codes.PermissionDenied, "absent"},
		"about a node of another kind":    {opResolve, "kind:pod", `{"identity":"web"}`, codes.PermissionDenied, "no node of the kind pod"},
		"a row the command does not list": {opBuild, "kind:candy", `{"identity":"web","form":"image"}`, codes.PermissionDenied, "has no permission"},
		"a row core alone calls":          {"bind", "kind:candy", `{"identity":"web"}`, codes.PermissionDenied, "core alone calls it"},
	} {
		if out, err := relayHostRow(ctx, c.row, c.key, []byte(c.request), header); status.Code(callerror.Answer(err)) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %s, %v; want %s: %s", name, out, err, c.code, c.want)
		}
	}
	builds, header := asking(t, servingPlugin{Key: "builds@v1", Provide: []spec.Key{"subcommand:builds"}, Rows: []spec.Word{opBuild}}, "subcommand:builds", "")
	if out, err := relayHostRow(builds, opBuild, "kind:candy", []byte(`{"identity":"absent","form":"image"}`), header); status.Code(callerror.Answer(err)) != codes.PermissionDenied || !strings.Contains(err.Error(), `"absent" is no node of the kind candy`) {
		t.Errorf("a command that may build, about no node: %s, %v", out, err)
	}
}

// TestHostCallScopeOwnsDeploymentKind drives the real ScopeFor wiring over statestore: the plugin
// that serves the deployment can get/put/commit its state, while another plugin is answered
// PermissionDenied (D-PROTO-12).
func TestHostCallScopeOwnsDeploymentKind(t *testing.T) {
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "55555555555555555555555555555555")
		delete(hostCallerAPIs, "plugin-substrate")
		delete(hostCallerCaps, "plugin-substrate")
		delete(hostCallerAPIs, "plugin-other")
		delete(hostCallerCaps, "plugin-other")
		hostAuthMu.Unlock()
	})
	deployments(t, map[spec.Ref]string{"app": "plugin-substrate"})
	recordCoreCall("55555555555555555555555555555555", hostCoreCall{Key: "kind:pod", Identity: "app", Context: t.Context()})
	callHeader := []byte(`{"call_id":"55555555555555555555555555555555","key":"kind:pod","project":"` + aProject + `","deadline":"60s","grace":"10s"}`)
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
			ScopeFor: func(ctx context.Context, row string, headerJSON []byte) *statestore.Scope {
				return hostCallScope(withHostCaller(ctx, caller), row, headerJSON)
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

// aProject is the digest of a project these tests record.
const aProject = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// scopeHost is the host service of one caller behind gRPC over an in-memory connection, whose ScopeFor is core's
// hostCallScope, so the header on the wire is the only source of the call's identity (D-PROTO-12).
func scopeHost(t *testing.T, st *statestore.Store, caller string) *sdk.Executor {
	t.Helper()
	return sdk.NewInProcExecutor(overSocket(t, &hostsvc.Server{
		Store: func() (*statestore.Store, error) { return st, nil },
		ScopeFor: func(ctx context.Context, row string, headerJSON []byte) *statestore.Scope {
			return hostCallScope(withHostCaller(ctx, caller), row, headerJSON)
		},
	}), "app")
}

// TestHostStoreRowsOverHostSocketCarryCallHeader drives get, put and commit through gRPC over an in-memory
// connection: the owner's HeaderJson authorizes its deployment state and another plugin
// carrying the same header is denied (D-PROTO-12).
func TestHostStoreRowsOverHostSocketCarryCallHeader(t *testing.T) {
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "66666666666666666666666666666666")
		delete(hostCallerAPIs, "plugin-owner")
		delete(hostCallerCaps, "plugin-owner")
		delete(hostCallerAPIs, "plugin-other-sock")
		delete(hostCallerCaps, "plugin-other-sock")
		hostAuthMu.Unlock()
	})
	deployments(t, map[spec.Ref]string{"app": "plugin-owner"})
	recordCoreCall("66666666666666666666666666666666", hostCoreCall{Key: "kind:pod", Identity: "app", Context: t.Context()})
	knowCaller(t, servingPlugin{Key: "plugin-owner", Provide: []spec.Key{"kind:pod"}})
	knowCaller(t, servingPlugin{Key: "plugin-other-sock", Provide: []spec.Key{"kind:vm"}})

	st, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatalf("statestore.Open: %v", err)
	}
	owner, other := scopeHost(t, st, "plugin-owner"), scopeHost(t, st, "plugin-other-sock")
	ctx := exec.ContextWithCallHeader(context.Background(), exec.CallHeader{
		CallID: "66666666666666666666666666666666", Key: "kind:pod", Project: aProject, Deadline: "60s", Grace: "10s",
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
	recordCoreCall("c-audit", hostCoreCall{Key: "kind:pod", Identity: "app", Context: t.Context()})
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
