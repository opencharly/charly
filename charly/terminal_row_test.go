package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/exitcode"
	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc"
)

// streamServer is a plugin whose `run` is this function.
type streamServer struct {
	pb.UnimplementedCharlyServer
	run func(pb.Charly_RunServer) error
}

func (s streamServer) Run(stream pb.Charly_RunServer) error { return s.run(stream) }

// runOn makes a `run` call of the command greet on a plugin behind a real connection.
func runOn(t *testing.T, run func(pb.Charly_RunServer) error, term terminal) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	header, err := callHeader("subcommand:greet", time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	return runTerminalRow(ctx, overSocket(t, streamServer{run: run}), raw, []byte(`{"config":{"args":["you"]},"directory":"/work"}`), term)
}

// A command written with the sdk accepts the call core sends, and its output and status come back.
func TestACommandOfTheSDKAcceptsTheCall(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runOn(t, func(stream pb.Charly_RunServer) error {
		return sdk.ServeCommand(stream, "greet", func(_ context.Context, c sdk.Command) error {
			_, _ = fmt.Fprintln(c.Stdout, "hello", c.Args[0], "in", c.Directory)
			_, _ = fmt.Fprintln(c.Stderr, "a warning")
			return &sdk.ExitCodeError{Code: 3}
		})
	}, terminal{input: typedInput(strings.NewReader(""), noWindow), out: &out, err: &errOut})
	var exit *exitcode.ExitCodeError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Errorf("the command ended with 3, the call with %v", err)
	}
	if out.String() != "hello you in /work\n" || errOut.String() != "a warning\n" {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

// The window's size and the input reach the command, and so does the end of the input.
func TestACommandGetsItsInput(t *testing.T) {
	input := strings.Repeat("a line of the input\n", 5000)
	var got []byte
	var size *terminalResize
	err := runOn(t, func(stream pb.Charly_RunServer) error {
		if _, err := stream.Recv(); err != nil {
			return err
		}
		for {
			frame, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
			}
			if err != nil {
				return err
			}
			var arm terminalArm
			if err := json.Unmarshal(frame.GetStreamJson(), &arm); err != nil {
				return err
			}
			if arm.Resize != nil {
				size = arm.Resize
			}
			if arm.Chunk != nil && arm.Chunk.Stream == "stdin" {
				got = append(got, arm.Chunk.Data...)
			}
		}
	}, terminal{input: typedInput(strings.NewReader(input), func() *terminalResize { return &terminalResize{Height: 40, Width: 120} })})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != input {
		t.Errorf("%d bytes of input arrived of %d", len(got), len(input))
	}
	if size == nil || *size != (terminalResize{Height: 40, Width: 120}) {
		t.Errorf("the window's size: %v", size)
	}
}

// A window that changes after the end of the input leaves the command alone.
func TestACommandGoesOnAfterItsInput(t *testing.T) {
	ended, changed := make(chan struct{}), make(chan struct{})
	err := runOn(t, func(stream pb.Charly_RunServer) error {
		for {
			if _, err := stream.Recv(); errors.Is(err, io.EOF) {
				close(ended)
				<-changed
				return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
			} else if err != nil {
				return err
			}
		}
	}, terminal{input: func(_ context.Context, send func(terminalArm) bool) {
		go func() {
			defer close(changed)
			<-ended
			if send(terminalArm{Resize: &terminalResize{Height: 40, Width: 120}}) {
				t.Error("something was sent after the end")
			}
		}()
	}})
	if err != nil {
		t.Fatal(err)
	}
}

// A command that ends while its input is still open ends the call.
func TestACommandDoesNotWaitForItsInput(t *testing.T) {
	in, open := io.Pipe()
	t.Cleanup(func() { _ = open.Close() })
	err := runOn(t, func(stream pb.Charly_RunServer) error {
		return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
	}, terminal{input: typedInput(in, noWindow)})
	if err != nil {
		t.Fatal(err)
	}
}

// overClient is a client whose calls are over before their first message is sent: gRPC says io.EOF to that send, and the
// receiving side has how the call ended.
type overClient struct{ pb.CharlyClient }

type overStream struct{ pb.Charly_RunClient }

func (c overClient) Run(ctx context.Context, opts ...grpc.CallOption) (pb.Charly_RunClient, error) {
	stream, err := c.CharlyClient.Run(ctx, opts...)
	return overStream{stream}, err
}

func (overStream) Send(*pb.TerminalFrame) error { return io.EOF }

// What a plugin says before it reads the request arrives: its exit status, or why it refuses.
func TestACallThatIsOverSaysHowItEnded(t *testing.T) {
	for want, run := range map[string]func(pb.Charly_RunServer) error{
		"it ended with status 4": func(stream pb.Charly_RunServer) error {
			return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":4}}`)})
		},
		"not here": func(pb.Charly_RunServer) error { return callerror.Errorf("denied", "not here") },
	} {
		client := overClient{overSocket(t, streamServer{run: run})}
		err := runTerminalRow(t.Context(), client, []byte(`{}`), []byte(`{}`), terminal{input: typedInput(strings.NewReader(""), noWindow)})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the call ended with %v, want %s", err, want)
		}
	}
}

// A plugin that breaks the stream's rules fails the call; none of it passes as success.
func TestACommandWithoutAnExitStatusFails(t *testing.T) {
	for name, frame := range map[string]string{
		"no frame":       "",
		"input it sends": `{"chunk":{"stream":"stdin","data":""}}`,
		"no arm":         `{}`,
		"no JSON":        `exit`,
	} {
		err := runOn(t, func(stream pb.Charly_RunServer) error {
			if frame == "" {
				return nil
			}
			return stream.Send(&pb.TerminalFrame{StreamJson: []byte(frame)})
		}, terminal{input: typedInput(strings.NewReader(""), noWindow), out: io.Discard, err: io.Discard})
		if err == nil {
			t.Errorf("%s: the call succeeded", name)
		}
	}
}

func noWindow() *terminalResize { return nil }

// readerFunc is a reader that is this function.
type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(buf []byte) (int, error) { return f(buf) }

// The new size of a window is sent when it changes, while the command waits for input.
func TestAChangedWindowReachesTheCommand(t *testing.T) {
	sizes := make(chan terminalResize, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var width atomic.Int64
	width.Store(80)
	in := readerFunc(func([]byte) (int, error) { // the first read is after the size was sent and its changes are awaited
		if first := <-sizes; first != (terminalResize{Height: 24, Width: 80}) {
			t.Errorf("the window at the start: %v", first)
		}
		width.Store(120)
		if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
			t.Error(err)
		}
		select {
		case second := <-sizes:
			if second != (terminalResize{Height: 24, Width: 120}) {
				t.Errorf("the window after its change: %v", second)
			}
		case <-ctx.Done():
			t.Error("the new size was not sent")
		}
		return 0, io.EOF
	})
	typedInput(in, func() *terminalResize { return &terminalResize{Height: 24, Width: int(width.Load())} })(ctx, func(arm terminalArm) bool {
		sizes <- *arm.Resize
		return true
	})
}
