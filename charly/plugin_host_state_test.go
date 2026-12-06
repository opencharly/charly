package main

import (
	"context"
	"encoding/json"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TestDeploymentScopeOwnsOnlyItsKindsProvider is D-PROTO-12's derivation: the dispatcher's scope
// owns nothing, and a peer's scope owns the deployment only when the peer is `deploy:<its kind>`.
func TestDeploymentScopeOwnsOnlyItsKindsProvider(t *testing.T) {
	dispatcher := &deploymentScope{identity: "comfyui", kind: "pod"}
	if dispatcher.stateScope() != nil {
		t.Fatal("the generic dispatcher's scope grants state access; it must only carry the scope onward")
	}
	for _, c := range []struct {
		class ProviderClass
		word  string
		owner bool
	}{
		{ClassDeployTarget, "pod", true},
		{ClassDeployTarget, "vm", false},
		{ClassCommand, "pod", false},
	} {
		if got := dispatcher.forProvider(c.class, c.word).owner; got != c.owner {
			t.Errorf("%s:%s owner = %v, want %v", c.class, c.word, got, c.owner)
		}
	}
	var none *deploymentScope
	if none.forProvider(ClassDeployTarget, "pod") != nil || none.stateScope() != nil {
		t.Fatal("a dispatch that serves no deployment must carry no scope")
	}
}

func stateReq(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return b
}

// TestHostStateIsServedOnlyToTheOwningProvider drives the three RPCs through the in-proc client —
// the path a compiled-in deploy provider takes — against a temp state root.
func TestHostStateIsServedOnlyToTheOwningProvider(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	ctx := context.Background()
	dispatcher := &deploymentScope{identity: "comfyui", kind: "pod"}
	key := spec.StateKey{Identity: "comfyui", Name: "binding"}
	value := spec.Opaque{"env": map[string]any{}}
	put := &pb.StorePutRequest{InputJson: stateReq(t, spec.PutInputWire{State: &value, Key: key})}
	get := &pb.StoreGetRequest{InputJson: stateReq(t, spec.StoreKeyWire{State: &key})}

	owner := &inprocExecutorClient{srv: &executorReverseServer{deployment: dispatcher.forProvider(ClassDeployTarget, "pod")}}
	if _, err := owner.Put(ctx, put); err != nil {
		t.Fatalf("the kind's provider: put: %v", err)
	}
	reply, err := owner.Get(ctx, get)
	if err != nil {
		t.Fatalf("the kind's provider: get: %v", err)
	}
	var gv spec.StoreValueWire
	if err := json.Unmarshal(reply.GetOutputJson(), &gv); err != nil || gv.State == nil {
		t.Fatalf("the kind's provider: get returned %s (%v)", reply.GetOutputJson(), err)
	}
	if _, err := owner.StateCommit(ctx, &pb.StateCommitRequest{InputJson: stateReq(t, spec.StateCommitInput{Identity: "comfyui"})}); status.Code(err) != codes.Aborted {
		t.Fatalf("the kind's provider: a stale commit = %v, want Aborted (the store is reached, the revision refused)", err)
	}

	for name, srv := range map[string]*executorReverseServer{
		"the generic dispatcher":        {deployment: dispatcher},
		"another kind's provider":       {deployment: dispatcher.forProvider(ClassDeployTarget, "vm")},
		"a dispatch with no deployment": {},
	} {
		c := &inprocExecutorClient{srv: srv}
		if _, err := c.Get(ctx, get); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: get = %v, want PermissionDenied", name, err)
		}
		if _, err := c.Put(ctx, put); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: put = %v, want PermissionDenied", name, err)
		}
		if _, err := c.StateCommit(ctx, &pb.StateCommitRequest{InputJson: stateReq(t, spec.StateCommitInput{Identity: "comfyui"})}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: commit = %v, want PermissionDenied", name, err)
		}
	}
	// The owner may not reach another deployment's state either.
	other := spec.StateKey{Identity: "openwebui", Name: "binding"}
	if _, err := owner.Get(ctx, &pb.StoreGetRequest{InputJson: stateReq(t, spec.StoreKeyWire{State: &other})}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the kind's provider reading another deployment = %v, want PermissionDenied", err)
	}
}

// TestDeploymentScopeRidesTheOutOfProcessCtx: the out-of-process path threads the scope on the ctx
// that InvokeWithExecutor reads.
func TestDeploymentScopeRidesTheOutOfProcessCtx(t *testing.T) {
	d := &deploymentScope{identity: "comfyui", kind: "pod", owner: true}
	if got := deploymentScopeFrom(withDeploymentScope(context.Background(), d)); got != d {
		t.Fatalf("deploymentScopeFrom = %v, want the threaded scope", got)
	}
	if deploymentScopeFrom(withDeploymentScope(context.Background(), nil)) != nil || deploymentScopeFrom(context.Background()) != nil {
		t.Fatal("no scope threaded must read back as none")
	}
}
