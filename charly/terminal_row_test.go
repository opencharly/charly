package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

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
	header, err := callHeader(ctx, "subcommand:greet", time.Now().Add(time.Minute))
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
type overClient struct {
	pb.CharlyClient
	says error
}

type overStream struct {
	pb.Charly_RunClient
	says error
}

func (c overClient) Run(ctx context.Context, opts ...grpc.CallOption) (pb.Charly_RunClient, error) {
	stream, err := c.CharlyClient.Run(ctx, opts...)
	return overStream{stream, c.says}, err
}

func (s overStream) Send(*pb.TerminalFrame) error { return s.says }

// What a plugin says before it reads the request arrives: its exit status, or why it refuses.
func TestACallThatIsOverSaysHowItEnded(t *testing.T) {
	for want, run := range map[string]func(pb.Charly_RunServer) error{
		"it ended with status 4": func(stream pb.Charly_RunServer) error {
			return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":4}}`)})
		},
		"not here": func(pb.Charly_RunServer) error { return callerror.Errorf("invalid", "not here") },
	} {
		client := overClient{overSocket(t, streamServer{run: run}), io.EOF}
		err := runTerminalRow(t.Context(), client, []byte(`{}`), []byte(`{}`), terminal{input: typedInput(strings.NewReader(""), noWindow)})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the call ended with %v, want %s", err, want)
		}
	}
}

// A request that cannot be sent is what the call failed of, whatever the plugin says.
func TestARequestThatCannotBeSentFailsTheCall(t *testing.T) {
	client := overClient{overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
	}}), errors.New("it is too large")}
	err := runTerminalRow(t.Context(), client, []byte(`{}`), []byte(`{}`), terminal{input: typedInput(strings.NewReader(""), noWindow)})
	if err == nil || err.Error() != "it is too large" {
		t.Errorf("the call ended with %v", err)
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
		if err == nil || name == "no JSON" && strings.Contains(err.Error(), "a command sends") {
			t.Errorf("%s: the call ended with %v", name, err)
		}
	}
}

func noWindow() *terminalResize { return nil }

// readerFunc is a reader that is this function.
type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(buf []byte) (int, error) { return f(buf) }

// The size is that of the window of the output, and there is none where the output is no terminal or has no size.
func TestTheWindowIsThatOfTheOutput(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = master.Close() }()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	was := os.Stdout
	defer func() { os.Stdout = was }()
	os.Stdout = file
	if got := windowSize(); got != nil {
		t.Errorf("the window of a file: %v", got)
	}
	os.Stdout = master
	for _, size := range []struct{ Row, Col, X, Y uint16 }{{}, {Row: 24}, {Col: 80}, {Row: 24, Col: 80}} {
		if _, _, failed := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&size))); failed != 0 {
			t.Fatal(failed)
		}
		got := windowSize()
		if whole := size.Row > 0 && size.Col > 0; whole != (got != nil) || whole && *got != (terminalResize{Height: 24, Width: 80}) {
			t.Errorf("the window of %v: %v", size, got)
		}
	}
	if here := hostTerminal(); here.out != io.Writer(os.Stdout) || here.err != io.Writer(os.Stderr) {
		t.Errorf("the terminal of this process: %v", here)
	}
}

// The new size of a window is sent when it changes, while the command waits for input. One that has none for a moment
// has nothing to send.
func TestAChangedWindowReachesTheCommand(t *testing.T) {
	sizes, gone := make(chan terminalResize, 2), make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var width atomic.Int64
	width.Store(80)
	in := readerFunc(func([]byte) (int, error) { // the first read is after the size was sent and its changes are awaited
		if first := <-sizes; first != (terminalResize{Height: 24, Width: 80}) {
			t.Errorf("the window at the start: %v", first)
		}
		for _, now := range []int64{0, 120} {
			width.Store(now)
			if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
				t.Error(err)
			}
			if now == 0 {
				<-gone
			}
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
	size := func() *terminalResize {
		if now := width.Load(); now > 0 {
			return &terminalResize{Height: 24, Width: int(now)}
		}
		select {
		case gone <- struct{}{}:
		default:
		}
		return nil
	}
	typedInput(in, size)(ctx, func(arm terminalArm) bool {
		if arm.Resize == nil {
			t.Error("a message without a size was sent")
			return true
		}
		sizes <- *arm.Resize
		return true
	})
}
