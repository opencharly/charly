package main

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// plugin_host_state.go — the host's `get` / `put` / `state_commit` (DESIGN §4.6) on the plugin reverse
// channel. The store and its serving logic are spec/statestore's (D-DEP-5: a deployment's realized state
// lives in the state root, written through `put` with a `state` key); this file only answers the three
// ExecutorService RPCs and derives WHO may use them.
//
// PERMISSION (D-PROTO-12; the §4.6 `state` row: "the caller's plugin owns that deployment's kind"). The
// host derives the scope from the dispatch it is serving — never from anything the plugin sends:
//
//   - dispatchDeployTarget serves ONE deployment (its name and kind word). It hands command:deploy a
//     reverse server carrying that deployment as a deploymentScope that does NOT own the kind:
//     command:deploy is the generic dispatcher, not the kind's provider.
//   - when that dispatcher invokes a peer (InvokeProvider), the peer's reverse server gets the scope
//     re-derived for the peer's identity (forProvider): it owns the kind only when the peer IS
//     `deploy:<kind>`, the provider of that deployment's kind.
//   - every other reverse server (a verb, a command, a build) carries no scope, so a `state` call there
//     is denied.

// deploymentScope is the deployment a reverse server's dispatch operates on.
type deploymentScope struct {
	identity spec.Ref // the deployment's name (the #StateKey identity)
	kind     string   // its kind word: the deploy provider that owns it
	owner    bool     // whether THIS reverse server's caller is that kind's provider
}

// forProvider is the scope of the reverse server for a peer the dispatch invokes as class:word.
func (d *deploymentScope) forProvider(class ProviderClass, word string) *deploymentScope {
	if d == nil {
		return nil
	}
	return &deploymentScope{identity: d.identity, kind: d.kind, owner: class == ClassDeployTarget && word == d.kind}
}

// stateScope is the statestore permission this scope grants: the owning provider may use the state of
// exactly its own deployment; anything else (and no scope at all) is denied.
func (d *deploymentScope) stateScope() *statestore.Scope {
	if d == nil || !d.owner {
		return nil
	}
	own := d.identity
	return &statestore.Scope{OwnsKind: func(identity spec.Ref) bool { return identity == own }}
}

type deploymentScopeKey struct{}

// withDeploymentScope threads a scope onto an out-of-process Invoke's ctx, where InvokeWithExecutor
// reads it into the reverse server it stands up (the in-proc path sets the field directly).
func withDeploymentScope(ctx context.Context, d *deploymentScope) context.Context {
	if d == nil {
		return ctx
	}
	return context.WithValue(ctx, deploymentScopeKey{}, d)
}

func deploymentScopeFrom(ctx context.Context) *deploymentScope {
	d, _ := ctx.Value(deploymentScopeKey{}).(*deploymentScope)
	return d
}

// hostStateStore opens the deployment state store under the state root (D-DEP-5).
func hostStateStore() (*statestore.Store, error) {
	st, err := statestore.OpenDefault()
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "the host state store: %v", err)
	}
	return st, nil
}

// Get serves the host `get` (DESIGN §4.6).
func (s *executorReverseServer) Get(_ context.Context, in *pb.StoreGetRequest) (*pb.StoreGetReply, error) {
	s.activity.touch()
	st, err := hostStateStore()
	if err != nil {
		return nil, err
	}
	return st.ServeGet(s.deployment.stateScope(), in)
}

// Put serves the host `put` (DESIGN §4.6).
func (s *executorReverseServer) Put(_ context.Context, in *pb.StorePutRequest) (*pb.StorePutReply, error) {
	s.activity.touch()
	st, err := hostStateStore()
	if err != nil {
		return nil, err
	}
	return st.ServePut(s.deployment.stateScope(), in)
}

// StateCommit serves the host `state_commit` (DESIGN §4.6).
func (s *executorReverseServer) StateCommit(_ context.Context, in *pb.StateCommitRequest) (*pb.Empty, error) {
	s.activity.touch()
	st, err := hostStateStore()
	if err != nil {
		return nil, err
	}
	return st.ServeStateCommit(s.deployment.stateScope(), in)
}
