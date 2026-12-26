package hostsvc

import (
	"context"
	"encoding/json"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Log answers the `log` row: the plugin's payload is its #LogRequest and its header the call header, whose key is the
// kind of the node. OnLog is core's receipt: it checks the request, derives the driver's input from the load and calls
// the driver, handing each #Stream arm to send. What it answers is the row's output, which the stream's last frame
// carries alone (D-PROTO-1, D-PROTO-10, D-ROLE-7).
func (s *Server) Log(in *pb.LogInput, stream pb.Charly_LogServer) error {
	return callerror.Answer(s.log(stream.Context(), in, stream))
}

func (s *Server) log(ctx context.Context, in *pb.LogInput, stream pb.Charly_LogServer) error {
	if s.OnLog == nil {
		return callerror.Errorf("unavailable", "the host does not answer the log row")
	}
	if err := check("#CallHeader", in.GetHeaderJson()); err != nil {
		return err
	}
	var header spec.CallHeader
	if err := json.Unmarshal(in.GetHeaderJson(), &header); err != nil {
		return callerror.Errorf("invalid", "#CallHeader: %s", err)
	}
	reply, err := s.OnLog(ctx, string(header.Key), in.GetLog(), in.GetHeaderJson(), func(arm []byte) error {
		return stream.Send(&pb.StreamFrame{StreamJson: arm})
	})
	if err != nil {
		return err
	}
	return stream.Send(&pb.StreamFrame{ReplyJson: reply})
}

// CheckStream holds one arm of a streaming row to #Stream (D-PROTO-6, D-PROTO-10).
func CheckStream(arm []byte) error { return check("#Stream", arm) }
