package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc"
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

	if _, err := relayHostRow(ctx, "resolve", "kind:relaytest", payload, header); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("denied request: err = %v, want a D-ROLE-7 denial", err)
	}
	if fc.gotHeader != nil {
		t.Fatal("a denied request reached the owner")
	}

	old := hostNodeInCallProject
	t.Cleanup(func() { hostNodeInCallProject = old })
	hostNodeInCallProject = func(project, node string) bool { return project == "proj" && node == "web" }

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
