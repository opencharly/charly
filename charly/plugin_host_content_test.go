package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestCoreHostServesImmutableContent(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	ctx := context.Background()
	if _, err := coreHostServer().Put(ctx, &pb.PutInput{Put: []byte(`{"content":null}`)}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed input returned %s", status.Code(err))
	}
	for _, tc := range []struct {
		wire  string
		bytes []byte
	}{{"", nil}, {"AP+A", []byte{0, 255, 128}}} {
		in, _ := json.Marshal(map[string]string{"content": tc.wire})
		out, err := coreHostServer().Put(ctx, &pb.PutInput{Put: in})
		if err != nil {
			t.Fatalf("production host content Put: %v", err)
		}
		want, err := storekit.DigestOf(tc.bytes)
		if err != nil {
			t.Fatal(err)
		}
		var receipt spec.PutOutput
		if err := json.Unmarshal(out.GetPut(), &receipt); err != nil || string(receipt.Digest) != want {
			t.Fatalf("receipt %+v err %v want %s", receipt, err, want)
		}
		in, _ = json.Marshal(map[string]string{"content": want})
		got, err := coreHostServer().Get(ctx, &pb.GetInput{Get: in})
		var value spec.StoreValueWire
		if err != nil || json.Unmarshal(got.GetGet(), &value) != nil || value.Content == nil || string(*value.Content) != tc.wire {
			t.Fatalf("digest read lost byte/presence: %+v %v", got, err)
		}
	}
}

func TestContentStoreOpenFailurePreservesHostState(t *testing.T) {
	state, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("test content store open failure")
	bound := bindHostContentStore(state, func(name string) (*storekit.Store, error) {
		if name != storekit.ImageStoreName {
			t.Fatalf("unexpected store %q", name)
		}
		return nil, want
	})
	key := spec.StateKey{Identity: "fixture", Name: "marker"}
	if _, err := bound.Put(key, spec.Opaque{"value": "kept"}); err != nil {
		t.Fatal(err)
	}
	got, err := bound.Get(key)
	if err != nil || got["value"] != "kept" {
		t.Fatalf("state returned %+v, %v", got, err)
	}

	host := hostsvc.NewInProcClient(&hostsvc.Server{Store: bound})
	ctx := context.Background()
	_, putErr := host.Put(ctx, &pb.PutInput{Put: []byte(`{"content":"AA=="}`)})
	_, getErr := host.Get(ctx, &pb.GetInput{Get: []byte(`{"content":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)})
	for _, err := range []error{putErr, getErr} {
		st := status.Convert(err)
		if st.Code() != codes.Unavailable || st.Message() != "image content store unavailable" || len(st.Details()) != 1 {
			t.Fatalf("content error: %v", err)
		}
	}
}
