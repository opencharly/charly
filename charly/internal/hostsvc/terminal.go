package hostsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// terminalStream is a terminal row's server side on the host service (Copy, Console, Run): Send queues a frame for the
// plugin, Recv reads what the plugin sent (D-PROTO-10).
type terminalStream interface {
	grpc.ServerStream
	Send(*pb.TerminalFrame) error
	Recv() (*pb.TerminalFrame, error)
}

// Terminal is one terminal call into the host service: the plugin's first frame carries the row's input and the call
// header, and each later one a #Stream arm (D-PROTO-10). Next reads the plugin's next arm, Send gives it a frame,
// and Stop ends its side: Next answers io.EOF after it.
type Terminal struct {
	ctx    context.Context
	stream terminalStream
	row    string
	callID string
	frames chan *pb.TerminalFrame
	stop   chan struct{}
	once   sync.Once
	// readErr is what the reader goroutine got as the stream ended; it is set before frames closes.
	readErr error
}

// Context is the call's context; it ends when the plugin stops the call (D-PROTO-8).
func (t *Terminal) Context() context.Context { return t.ctx }

// Next is the plugin's next #Stream arm, or io.EOF at the end of its messages or after Stop.
func (t *Terminal) Next() ([]byte, error) {
	select {
	case <-t.stop:
		return nil, io.EOF
	case frame, ok := <-t.frames:
		if !ok {
			return nil, t.readErr
		}
		if len(frame.GetHeaderJson()) != 0 || len(frame.GetInputJson()) != 0 || len(frame.GetStreamJson()) == 0 {
			return nil, callerror.Errorf("invalid", "%s: a frame after the first carries one stream arm and nothing else", t.row)
		}
		if got := frame.GetCallId(); got != "" && got != t.callID {
			return nil, callerror.Errorf("invalid", "%s: a frame names the call %q, not %q", t.row, got, t.callID)
		}
		return frame.GetStreamJson(), nil
	}
}

// Send gives the plugin one #Stream arm.
func (t *Terminal) Send(arm []byte) error { return t.stream.Send(&pb.TerminalFrame{StreamJson: arm}) }

// Stop ends the plugin's side: Next answers io.EOF afterwards.
func (t *Terminal) Stop() { t.once.Do(func() { close(t.stop) }) }

// read passes the plugin's frames on until the stream ends or Stop is called.
func (t *Terminal) read(stream terminalStream) {
	defer close(t.frames)
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.readErr = err
			return
		}
		select {
		case t.frames <- frame:
		case <-t.stop:
			return
		}
	}
}

// terminal answers a terminal row of the host service: the first frame is checked for the input, the call header and
// its id (D-PROTO-6), and serve is given the plugin's stream of #Stream arms and core's receipt.
func (s *Server) terminal(row string, serve func(context.Context, string, []byte, []byte, *Terminal) error, stream terminalStream) error {
	if serve == nil {
		return callerror.Errorf("unavailable", "the host does not answer the %s row", row)
	}
	first, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return callerror.Errorf("invalid", "%s: the stream ended before its first frame", row)
	}
	if err != nil {
		return err
	}
	if err := check("#CallHeader", first.GetHeaderJson()); err != nil {
		return err
	}
	if first.GetCallId() == "" || len(first.GetInputJson()) == 0 || len(first.GetStreamJson()) != 0 {
		return callerror.Errorf("invalid", "%s: the first frame carries the row's input, the call header and its id, and no stream arm (D-PROTO-10)", row)
	}
	var header spec.CallHeader
	if err := json.Unmarshal(first.GetHeaderJson(), &header); err != nil {
		return callerror.Errorf("invalid", "#CallHeader: %s", err)
	}
	if string(header.CallID) != first.GetCallId() {
		return callerror.Errorf("invalid", "%s: the first frame names the call %q, not %q", row, first.GetCallId(), header.CallID)
	}
	term := &Terminal{ctx: stream.Context(), stream: stream, row: row, callID: first.GetCallId(), frames: make(chan *pb.TerminalFrame), stop: make(chan struct{})}
	go term.read(stream)
	defer term.Stop()
	return serve(term.ctx, string(header.Key), first.GetInputJson(), first.GetHeaderJson(), term)
}

// Copy answers the `copy` row: the plugin's first frame carries its #CopyRequest and the call header, and the frames
// after it the archive of an `into` in chunks of stdin (D-PROTO-10, D-VENUE-6). Each arm OnCopy sends goes back as a
// frame, and the end of the call is its answer (D-PROTO-1).
func (s *Server) Copy(stream pb.Charly_CopyServer) error {
	return callerror.Answer(s.terminal("copy", s.OnCopy, stream))
}

// Console answers the `console` row: a bidirectional terminal on the deployment's console (D-VENUE-6), whose first
// frame carries the plugin's #NodeRequest and the call header (D-PROTO-10). Each arm OnConsole sends goes back as a
// frame, and the end of the call is its answer (D-PROTO-1).
func (s *Server) Console(stream pb.Charly_ConsoleServer) error {
	return callerror.Answer(s.terminal("console", s.OnConsole, stream))
}

// Run answers the `run` row: a plugin starts a command of charly and is its terminal (D-PROTO-25). The first frame carries
// the #RunInput and the call header, and the end of the call is its answer (D-PROTO-1).
func (s *Server) Run(stream pb.Charly_RunServer) error {
	return callerror.Answer(s.terminal("run", s.OnRun, stream))
}

var (
	_ terminalStream = (pb.Charly_CopyServer)(nil)
	_ terminalStream = (pb.Charly_ConsoleServer)(nil)
	_ terminalStream = (pb.Charly_RunServer)(nil)
)
