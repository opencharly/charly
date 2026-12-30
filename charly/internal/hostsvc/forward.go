package hostsvc

import (
	"context"
	"encoding/json"

	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Forward gives the address of a port of a venue, which holds until the call being served ends (D-VENUE-5).
func (s *Server) Forward(ctx context.Context, in *pb.ForwardInput) (*pb.ForwardOutput, error) {
	out, err := s.forward(ctx, in.GetHeaderJson(), in.GetForward())
	if err != nil {
		return nil, callerror.Answer(err)
	}
	return &pb.ForwardOutput{Forward: out}, nil
}

func (s *Server) forward(ctx context.Context, headerJSON, request []byte) ([]byte, error) {
	var in spec.ForwardInput
	if err := readRequest("forward", headerJSON, request, &in); err != nil {
		return nil, err
	}
	call, ex, err := s.venue(ctx, "forward", in.Identity, headerJSON)
	if err != nil {
		return nil, err
	}
	open, end := context.WithCancelCause(call)
	answered := context.AfterFunc(ctx, func() { end(context.Cause(ctx)) }) // nobody gets the address of a request that is over
	address, err := specexec.Forward(open, ex, in.Host, in.Port)
	switch {
	case !answered():
		return nil, context.Cause(ctx)
	case call.Err() != nil:
		return nil, context.Cause(call)
	case err != nil:
		return nil, callerror.Errorf("unavailable", "forward: port %d of the venue %q: %s", in.Port, in.Identity, err)
	}
	return json.Marshal(spec.ForwardOutput{Address: address})
}

// venue is the answer of OnVenue.
func (s *Server) venue(ctx context.Context, row string, identity spec.Ref, headerJSON []byte) (context.Context, spec.DeployExecutor, error) {
	if s.OnVenue == nil {
		return nil, nil, callerror.Errorf("unavailable", "%s: the host has no venue", row)
	}
	return s.OnVenue(ctx, row, identity, headerJSON)
}
