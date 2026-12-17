package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// TestInvokeRowRunIsSubcommandOnly pins the row-class guard: the `run` row belongs to a subcommand,
// so a verb (or any other class) sent opRun is refused before any client call.
func TestInvokeRowRunIsSubcommandOnly(t *testing.T) {
	_, err := invokeRow(context.Background(), nil, ClassVerb, "gpu", "", "", opRun, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "has no run method") {
		t.Fatalf("invokeRow(verb, opRun) err = %v, want the subcommand-only refusal", err)
	}
}

// fakeResolveClient records the ResolveInput a kind load sends and echoes its NodeInput body as
// the resolve value.
type fakeResolveClient struct {
	pb.CharlyClient
	in *pb.ResolveInput
}

func (f *fakeResolveClient) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	f.in = in
	var node spec.NodeInput
	_ = json.Unmarshal(in.GetResolve(), &node)
	body, _ := json.Marshal(spec.ResolveOutput{Value: node.Body})
	return &pb.ResolveOutput{Resolve: body}, nil
}

// TestInvokeRowKindLoadCarriesStandaloneBody pins that a host-predecoded standalone value travels
// in the operation's structural env (foldCandyKind / foldSubstrateKind) and reaches the resolve
// row as the #NodeInput body, not as an empty body.
func TestInvokeRowKindLoadCarriesStandaloneBody(t *testing.T) {
	env, err := json.Marshal(spec.StructuralKindLoadEnv{Standalone: &spec.StandaloneLoad{
		Shape: "candy-layer",
		Body:  json.RawMessage(`{"description":"Postgres 16 + contrib.","skills":[".agents/skills"]}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeResolveClient{}
	if _, err := invokeRow(context.Background(), client, ClassKind, "candy", "", "postgresql", opLoad, nil, env); err != nil {
		t.Fatalf("invokeRow(kind, opLoad): %v", err)
	}
	if client.in == nil {
		t.Fatal("the resolve row was not called")
	}
	var node spec.NodeInput
	if err := json.Unmarshal(client.in.GetResolve(), &node); err != nil {
		t.Fatalf("decode #NodeInput: %v", err)
	}
	if node.Identity != "postgresql" {
		t.Errorf("identity = %q, want postgresql", node.Identity)
	}
	raw, _ := json.Marshal(node.Body)
	if !strings.Contains(string(raw), "Postgres 16 + contrib.") || !strings.Contains(string(raw), ".agents/skills") {
		t.Errorf("body = %s, want the standalone candy value (description + skills)", raw)
	}
}
