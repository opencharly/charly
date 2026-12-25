package hostsvc

import (
	"context"
	pb "github.com/opencharly/spec/proto"
	"testing"
)

type forwardTestServer struct {
	pb.UnimplementedCharlyServer
	t   *testing.T
	ctx context.Context
	in  *pb.ForwardInput
	out *pb.ForwardOutput
}

func (s forwardTestServer) Forward(ctx context.Context, in *pb.ForwardInput) (*pb.ForwardOutput, error) {
	if ctx != s.ctx || in != s.in {
		s.t.Fatal("in-proc adapter changed the caller context or request")
	}
	return s.out, nil
}

func TestInProcForwardPreservesRequestAndTypedRefusal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	in := &pb.ForwardInput{HeaderJson: []byte(`{"call_id":"test-call"}`)}
	out := &pb.ForwardOutput{ErrorJson: []byte(`{"code":"denied","message":"fixture refused"}`)}
	client := NewInProcClient(forwardTestServer{t: t, ctx: ctx, in: in, out: out})
	got, err := client.Forward(ctx, in)
	if err != nil || got != out {
		t.Fatalf("reply = %v, %v; want unmodified typed refusal", got, err)
	}
}
