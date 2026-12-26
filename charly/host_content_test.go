package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// contentCaller is a plugin that core has called, which asks the host over the wire. It serves no deployment.
func contentCaller(t *testing.T, st *statestore.Store) (*sdk.Executor, context.Context) {
	t.Helper()
	const id = "77777777777777777777777777777777"
	knowCaller(t, servingPlugin{Key: "source@v1", Provide: []spec.Key{"kind:source"}})
	recordCoreCall(id, hostCoreCall{Key: "kind:source", Project: aProject, Identity: "app", Context: t.Context()})
	t.Cleanup(func() { forgetCoreCall(id) })
	return scopeHost(t, st, "source@v1"), exec.ContextWithCallHeader(t.Context(), exec.CallHeader{
		CallID: id, Key: "kind:source", Project: aProject, Deadline: "60s", Grace: "10s",
	})
}

// TestContentComesBackByItsDigest (D-STORE-3): core answers a put with the digest of the bytes, and a get of that
// digest with the same bytes, none at all included.
func TestContentComesBackByItsDigest(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	st, err := openHostStore()
	if err != nil {
		t.Fatal(err)
	}
	host, ctx := contentCaller(t, st)
	for wire, bytes := range map[spec.Base64][]byte{"": nil, "AP+A": {0, 255, 128}} {
		want, err := storekit.DigestOf(bytes)
		if err != nil {
			t.Fatal(err)
		}
		put, err := host.Put(ctx, spec.PutInputWire{Content: &wire})
		if err != nil || string(put.Digest) != want {
			t.Fatalf("put %q = %+v, %v, want %s", wire, put, err, want)
		}
		got, err := host.Get(ctx, spec.StoreKeyWire{Content: put.Digest})
		if err != nil || got.Content == nil || *got.Content != wire {
			t.Errorf("get %s = %+v, %v, want %q", want, got, err, wire)
		}
	}
	missing := spec.Digest("sha256:" + strings.Repeat("a", 64))
	if _, err := host.Get(ctx, spec.StoreKeyWire{Content: missing}); status.Code(err) != codes.NotFound {
		t.Errorf("a digest nothing has: %v, want NotFound", err)
	}
}

// TestStateIsServedWithoutAContentStore: when the content store does not open, only its rows are refused, and the
// answer does not name the reason, which may hold a path of the host.
func TestStateIsServedWithoutAContentStore(t *testing.T) {
	state, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := withContentStore(state, nil, errors.New("open /home/someone/cache: no space left"))
	key := spec.StateKey{Identity: "app", Name: "marker"}
	if _, err := st.Put(key, spec.Opaque{"value": "kept"}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Get(key); err != nil || got["value"] != "kept" {
		t.Errorf("state = %+v, %v", got, err)
	}
	host, ctx := contentCaller(t, st)
	wire := spec.Base64("AA==")
	_, put := host.Put(ctx, spec.PutInputWire{Content: &wire})
	_, get := host.Get(ctx, spec.StoreKeyWire{Content: spec.Digest("sha256:" + strings.Repeat("a", 64))})
	for row, err := range map[string]error{"put": put, "get": get} {
		if status.Code(err) != codes.Unavailable || strings.Contains(err.Error(), "someone") {
			t.Errorf("%s: %v, want Unavailable without the path", row, err)
		}
	}
}

// TestTheHostStoreOpensWithoutAContentStore: a user without a home has no cache root, and still has the state.
func TestTheHostStoreOpensWithoutAContentStore(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "CHARLY_CACHE_HOME", "CHARLY_CACHE_DIR"} {
		t.Setenv(name, "")
	}
	if _, err := storekit.Open(); err == nil {
		t.Fatal("the content store opened, so this test shows nothing")
	}
	st, err := openHostStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(spec.StateKey{Identity: "app", Name: "marker"}, spec.Opaque{"value": "kept"}); err != nil {
		t.Error(err)
	}
}
