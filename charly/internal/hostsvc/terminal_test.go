package hostsvc

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// terminalFirst is the first frame of a terminal call: the row's input, the call header and its id (D-PROTO-10).
func terminalFirst(input string) *pb.TerminalFrame {
	return &pb.TerminalFrame{InputJson: []byte(input), HeaderJson: []byte(aHeader), CallId: "0123456789abcdef0123456789abcdef"}
}

// armsUntilEnd reads a terminal call to its end: each frame's #Stream arm and the error that ended it.
func armsUntilEnd(t *testing.T, recv func() (*pb.TerminalFrame, error)) ([]string, error) {
	t.Helper()
	var arms []string
	for {
		frame, err := recv()
		if errors.Is(err, io.EOF) {
			return arms, nil
		}
		if err != nil {
			return arms, err
		}
		if arm := frame.GetStreamJson(); len(arm) > 0 {
			arms = append(arms, string(arm))
		}
	}
}

// TestCopyRelaysTheStreamAndTheEndIsItsAnswer (D-PROTO-1, D-PROTO-10): the handler gets the key, the caller's request
// and the call header, reads the caller's #Stream arms through Next, sends frames back through Send, and the end of
// the call is its answer.
func TestCopyRelaysTheStreamAndTheEndIsItsAnswer(t *testing.T) {
	var got []string
	client := NewInProcClient(&Server{OnCopy: func(_ context.Context, key string, payload, headerJSON []byte, term *Terminal) error {
		got = append(got, key, string(payload), string(headerJSON))
		for {
			arm, err := term.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := term.Send(arm); err != nil {
				return err
			}
		}
	}})
	stream, err := client.Copy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(terminalFirst(`{"identity":"web","into":"/srv"}`)); err != nil {
		t.Fatal(err)
	}
	arms := []string{`{"chunk":{"stream":"stdin","data":"YQ=="}}`, `{"chunk":{"stream":"stdin","data":"Yg=="}}`}
	for _, arm := range arms {
		if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(arm)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	back, err := armsUntilEnd(t, stream.Recv)
	if err != nil || !slices.Equal(back, arms) {
		t.Fatalf("got %q and %v, want %q", back, err, arms)
	}
	if len(got) != 3 || got[0] != "kind:pod" || got[1] != `{"identity":"web","into":"/srv"}` || got[2] != aHeader {
		t.Errorf("core was handed %q", got)
	}
}

// TestConsoleRelaysBothWaysUntilTheCallEnds (D-PROTO-10): the handler and the caller send to one another on one call,
// and the end of the caller's messages ends it.
func TestConsoleRelaysBothWaysUntilTheCallEnds(t *testing.T) {
	client := NewInProcClient(&Server{OnConsole: func(_ context.Context, key string, payload, headerJSON []byte, term *Terminal) error {
		if key != "kind:pod" || string(payload) != `{"identity":"web"}` {
			t.Errorf("core was handed %q %q", key, payload)
		}
		if err := term.Send([]byte(`{"chunk":{"stream":"stdout","data":"aGk="}}`)); err != nil {
			return err
		}
		arm, err := term.Next()
		if err != nil {
			return err
		}
		return term.Send(arm)
	}})
	stream, err := client.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(terminalFirst(`{"identity":"web"}`)); err != nil {
		t.Fatal(err)
	}
	want := []string{`{"chunk":{"stream":"stdout","data":"aGk="}}`, `{"chunk":{"stream":"stdin","data":"eA=="}}`}
	first, err := stream.Recv()
	if err != nil || string(first.GetStreamJson()) != want[0] {
		t.Fatalf("first frame %q, %v", first.GetStreamJson(), err)
	}
	if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(want[1])}); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	back, err := armsUntilEnd(t, stream.Recv)
	if err != nil || !slices.Equal(back, want[1:]) {
		t.Fatalf("got %q and %v, want %q", back, err, want[1:])
	}
}

// TestATerminalRowRefusesAFrameAfterTheFirstWithInput (D-PROTO-6): a frame after the first carries one #Stream arm
// and nothing else, and one that names another call is refused.
func TestATerminalRowRefusesAFrameAfterTheFirstWithInput(t *testing.T) {
	client := NewInProcClient(&Server{OnCopy: func(_ context.Context, _ string, _, _ []byte, term *Terminal) error {
		for {
			if _, err := term.Next(); err != nil {
				return err
			}
		}
	}})
	for name, frame := range map[string]*pb.TerminalFrame{
		"an input again": {InputJson: []byte(`{}`), StreamJson: []byte(`{"chunk":{"stream":"stdin","data":"YQ=="}}`)},
		"another call":   {CallId: strings.Repeat("f", 32), StreamJson: []byte(`{"chunk":{"stream":"stdin","data":"YQ=="}}`)},
	} {
		stream, err := client.Copy(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(terminalFirst(`{"identity":"web","into":"/srv"}`)); err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(frame); err != nil {
			t.Fatal(err)
		}
		_, err = armsUntilEnd(t, stream.Recv)
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "copy") {
			t.Errorf("%s: got %v, want invalid naming the row", name, err)
		}
	}
}

// TestATerminalRowCoreDoesNotAnswerIsUnavailable: without its handler the row is answered unavailable, as before.
func TestATerminalRowCoreDoesNotAnswerIsUnavailable(t *testing.T) {
	client := NewInProcClient(&Server{})
	stream, err := client.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The row may be answered before this frame is sent. Send then says io.EOF, and Recv says why it ended.
	if err := stream.Send(terminalFirst(`{"identity":"web"}`)); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	_, err = armsUntilEnd(t, stream.Recv)
	if status.Code(err) != codes.Unavailable || callerror.Received(err, nil) == nil {
		t.Errorf("got %v, want unavailable", err)
	}
}

// TestATerminalRowRefusesAFirstFrameOutsideItsShape (D-PROTO-6, D-PROTO-10): the first frame carries the row's input,
// the call header and its id, and no stream arm; a stream that ends before it, or a first frame that breaks any of
// these, is refused `invalid` and the handler is not called.
func TestATerminalRowRefusesAFirstFrameOutsideItsShape(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef"
	for name, c := range map[string]struct {
		frames []*pb.TerminalFrame
		want   string
	}{
		"no first frame":      {frames: nil, want: "ended before its first frame"},
		"a header not shaped": {frames: []*pb.TerminalFrame{{InputJson: []byte(`{}`), HeaderJson: []byte(`{"call_id":"x"}`), CallId: id}}, want: "#CallHeader"},
		"no call id":          {frames: []*pb.TerminalFrame{{InputJson: []byte(`{}`), HeaderJson: []byte(aHeader)}}, want: "carries the row's input"},
		"no input":            {frames: []*pb.TerminalFrame{{HeaderJson: []byte(aHeader), CallId: id}}, want: "carries the row's input"},
		"a stream arm":        {frames: []*pb.TerminalFrame{{InputJson: []byte(`{}`), HeaderJson: []byte(aHeader), CallId: id, StreamJson: []byte(`{"chunk":{"stream":"stdin","data":"YQ=="}}`)}}, want: "carries the row's input"},
		"another call's id":   {frames: []*pb.TerminalFrame{{InputJson: []byte(`{}`), HeaderJson: []byte(aHeader), CallId: strings.Repeat("f", 32)}}, want: "names the call"},
	} {
		called := false
		client := NewInProcClient(&Server{OnCopy: func(context.Context, string, []byte, []byte, *Terminal) error {
			called = true
			return nil
		}})
		stream, err := client.Copy(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, frame := range c.frames {
			if err := stream.Send(frame); err != nil {
				t.Fatal(err)
			}
		}
		if err := stream.CloseSend(); err != nil {
			t.Fatal(err)
		}
		_, err = armsUntilEnd(t, stream.Recv)
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), c.want) || called {
			t.Errorf("%s: got %v (handler called: %t), want invalid naming %q", name, err, called, c.want)
		}
	}
}
