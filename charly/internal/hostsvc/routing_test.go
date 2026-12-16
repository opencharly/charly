package hostsvc

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
)

type fakeClient struct {
	pb.CharlyClient
	resolve func(*pb.ResolveInput) (*pb.ResolveOutput, error)
	call    func(*pb.CallInput) (*pb.CallOutput, error)
}

func (f *fakeClient) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	return f.resolve(in)
}
func (f *fakeClient) Call(_ context.Context, in *pb.CallInput, _ ...grpc.CallOption) (*pb.CallOutput, error) {
	return f.call(in)
}

func TestRegistryRelayRoutesToTheOwner(t *testing.T) {
	reg := NewRegistry()
	var gotHeader []byte
	reg.Register("kind:init", &fakeClient{
		resolve: func(in *pb.ResolveInput) (*pb.ResolveOutput, error) {
			gotHeader = in.GetHeaderJson()
			return &pb.ResolveOutput{Resolve: []byte(`{"value":"ok"}`)}, nil
		},
	})
	relay := reg.Relay(nil)
	if _, err := NewRegistry().Relay(nil)(context.Background(), "resolve", "kind:missing", nil, nil); err == nil {
		t.Fatal("an unowned key was relayed")
	}
	out, err := relay(context.Background(), "resolve", "kind:init", []byte(`{"identity":"kind:init"}`), []byte(`{"key":"kind:init"}`))
	if err != nil {
		t.Fatalf("relay: %v", err)
	}
	if string(out) != `{"value":"ok"}` {
		t.Errorf("reply = %q", out)
	}
	if string(gotHeader) != `{"key":"kind:init"}` {
		t.Errorf("the call header was not forwarded to the owner: %q", gotHeader)
	}
}

func TestRegistryRelayAuthorizerAndErrors(t *testing.T) {
	reg := NewRegistry()
	reg.Register("api:enc", &fakeClient{
		call: func(in *pb.CallInput) (*pb.CallOutput, error) {
			return &pb.CallOutput{ErrorJson: []byte(`{"code":"denied","message":"not yours"}`)}, nil
		},
	})
	deny := func(context.Context, string, string) error { return errors.New("scope refused") }
	if _, err := reg.Relay(deny)(context.Background(), "call", "api:enc", nil, nil); err == nil {
		t.Fatal("the authorizer's refusal was ignored")
	}
	if _, err := reg.Relay(nil)(context.Background(), "call", "api:enc", nil, nil); err == nil {
		t.Fatal("the owner's error_json was returned as success")
	}
	if _, err := reg.Relay(nil)(context.Background(), "nope", "api:enc", nil, nil); err == nil {
		t.Fatal("an unknown row was answered")
	}
}
