package hostsvc

import (
	"context"
	"encoding/json"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Change answers a row that changes a deployment: `realize`, `transition`, `capture` and `restore` (D-ROLE-7,
// D-PROTO-1). It receives the row name, the key the call header names, the caller's #CallerRequest and the call
// header; each #Stream arm of a streaming row goes to send (nil for `transition`), and the answer is the row's
// output.
type Change func(ctx context.Context, method, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error)

// change hands one change row to OnChange: the call header names the key, and a header that is no #CallHeader is
// invalid before anything runs.
func (s *Server) change(ctx context.Context, method string, headerJSON, payload []byte, send func(arm []byte) error) ([]byte, error) {
	if err := check("#CallHeader", headerJSON); err != nil {
		return nil, err
	}
	var header spec.CallHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, callerror.Errorf("invalid", "#CallHeader: %s", err)
	}
	if s.OnChange == nil {
		return nil, callerror.Errorf("unavailable", "the host does not answer the %s row", method)
	}
	return s.OnChange(ctx, method, string(header.Key), payload, headerJSON, send)
}

// Transition answers the `transition` row (D-ROLE-7): the caller's #TransitionRequest is handed to core, and its
// answer is the row's output, #Done.
func (s *Server) Transition(ctx context.Context, in *pb.TransitionInput) (*pb.TransitionOutput, error) {
	reply, err := s.change(ctx, "transition", in.GetHeaderJson(), in.GetTransition(), nil)
	if err != nil {
		return nil, callerror.Answer(err)
	}
	return &pb.TransitionOutput{Transition: reply}, nil
}

// Realize answers the `realize` row: the caller's #NodeRequest is handed to core, each #Stream arm goes in a frame of
// its own and the last frame carries the row's output, #RealizeOutput (D-PROTO-1, D-PROTO-10).
func (s *Server) Realize(in *pb.RealizeInput, stream pb.Charly_RealizeServer) error {
	return callerror.Answer(s.streamChange(stream.Context(), "realize", in.GetHeaderJson(), in.GetRealize(), func(arm []byte) error {
		return stream.Send(&pb.StreamFrame{StreamJson: arm})
	}, func(reply []byte) error {
		return stream.Send(&pb.StreamFrame{ReplyJson: reply})
	}))
}

// Capture answers the `capture` row: the caller's #CaptureRequest is handed to core, its #Stream arms and its output
// as `realize` carries them.
func (s *Server) Capture(in *pb.CaptureInput, stream pb.Charly_CaptureServer) error {
	return callerror.Answer(s.streamChange(stream.Context(), "capture", in.GetHeaderJson(), in.GetCapture(), func(arm []byte) error {
		return stream.Send(&pb.StreamFrame{StreamJson: arm})
	}, func(reply []byte) error {
		return stream.Send(&pb.StreamFrame{ReplyJson: reply})
	}))
}

// Restore answers the `restore` row: the caller's #RestoreRequest is handed to core, its #Stream arms and its output
// as `realize` carries them.
func (s *Server) Restore(in *pb.RestoreInput, stream pb.Charly_RestoreServer) error {
	return callerror.Answer(s.streamChange(stream.Context(), "restore", in.GetHeaderJson(), in.GetRestore(), func(arm []byte) error {
		return stream.Send(&pb.StreamFrame{StreamJson: arm})
	}, func(reply []byte) error {
		return stream.Send(&pb.StreamFrame{ReplyJson: reply})
	}))
}

// streamChange answers a streaming change row: core's answer goes on in the last frame, alone.
func (s *Server) streamChange(ctx context.Context, method string, headerJSON, payload []byte, send func([]byte) error, reply func([]byte) error) error {
	out, err := s.change(ctx, method, headerJSON, payload, send)
	if err != nil {
		return err
	}
	return reply(out)
}
