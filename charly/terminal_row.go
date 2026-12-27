package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/exitcode"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"golang.org/x/term"
)

// terminal is where the input of a command comes from and its output goes (D-PROTO-10).
type terminal struct {
	// input sends what is typed and the window's size, in their order, and returns when the input has ended.
	input    func(ctx context.Context, send func(terminalArm) bool)
	out, err io.Writer
}

// terminalKey is where the context of a call has the terminal of its command, when that is not the one of this process.
type terminalKey struct{}

// terminalOf is the terminal of the command that is called in ctx.
func terminalOf(ctx context.Context) terminal {
	if t, ok := ctx.Value(terminalKey{}).(terminal); ok {
		return t
	}
	return hostTerminal()
}

// hostTerminal is the terminal of this process. A read from the terminal by a process in its background fails
// instead of stopping the process, so such a command gets no input.
func hostTerminal() terminal {
	signal.Ignore(syscall.SIGTTIN)
	return terminal{input: typedInput(os.Stdin, windowSize), out: os.Stdout, err: os.Stderr}
}

// windowSize is the size of the window of this process, nil when there is no window.
func windowSize() *terminalResize {
	width, height, _ := term.GetSize(int(os.Stdout.Fd())) // none where it fails
	if width == 0 || height == 0 {
		return nil
	}
	return &terminalResize{Height: height, Width: width}
}

// typedInput is the input of a terminal: the size of its window, each change of it, and what is read from in.
func typedInput(in io.Reader, size func() *terminalResize) func(context.Context, func(terminalArm) bool) {
	return func(ctx context.Context, send func(terminalArm) bool) {
		if now := size(); now != nil {
			send(terminalArm{Resize: now})
			changed := make(chan os.Signal, 1)
			signal.Notify(changed, syscall.SIGWINCH)
			go func() {
				defer signal.Stop(changed)
				for {
					select {
					case <-ctx.Done():
						return
					case <-changed:
						if now := size(); now != nil && !send(terminalArm{Resize: now}) {
							return
						}
					}
				}
			}()
		}
		buf := make([]byte, 32<<10)
		for {
			n, err := in.Read(buf)
			if n > 0 && !send(terminalArm{Chunk: &terminalChunk{Stream: "stdin", Data: buf[:n]}}) || err != nil {
				return
			}
		}
	}
}

// terminalArm is one #Stream message; exactly one field is set.
type terminalArm struct {
	Chunk  *terminalChunk  `json:"chunk,omitempty"`
	Resize *terminalResize `json:"resize,omitempty"`
	Exit   *terminalExit   `json:"exit,omitempty"`
}

type terminalChunk struct {
	Stream string `json:"stream"`
	Data   []byte `json:"data"`
}

type terminalResize struct {
	Height int `json:"height"`
	Width  int `json:"width"`
}

type terminalExit struct {
	ExitStatus int `json:"exit_status"`
}

// runTerminalRow makes a `run` call (D-PROTO-10): the first frame is the request, and then the two sides stream
// until the plugin sends the command's exit status.
func runTerminalRow(ctx context.Context, client pb.CharlyClient, hdr []byte, payload json.RawMessage, t terminal) error {
	var header spec.CallHeader
	if err := json.Unmarshal(hdr, &header); err != nil {
		return fmt.Errorf("call header: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.Run(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&pb.TerminalFrame{InputJson: payload, HeaderJson: hdr, CallId: string(header.CallID)}); err != nil && !errors.Is(err, io.EOF) { // EOF: the call is over, and Recv says how it ended
		return err
	}
	sendTerminalInput(ctx, stream, t)
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return errors.New("it ended without an exit status")
		}
		if err != nil {
			return err
		}
		arm, err := receivedArm(frame.GetStreamJson())
		if err != nil {
			return err
		}
		switch {
		case arm.Exit != nil:
			if code := arm.Exit.ExitStatus; code != 0 {
				return &exitcode.ExitCodeError{Code: code, Err: fmt.Errorf("it ended with status %d", code)}
			}
			return nil
		case arm.Chunk != nil && arm.Chunk.Stream == "stdout":
			if _, err := t.out.Write(arm.Chunk.Data); err != nil {
				return err
			}
		case arm.Chunk != nil && arm.Chunk.Stream == "stderr":
			if _, err := t.err.Write(arm.Chunk.Data); err != nil {
				return err
			}
		default:
			return callerror.Errorf("invalid", "#Stream: a command sends its output and its exit status, and nothing else")
		}
	}
}

// armJSON is one #Stream message as it is sent.
func armJSON(arm terminalArm) []byte {
	raw, _ := json.Marshal(arm) // numbers and bytes, which JSON always has a form for
	return raw
}

// receivedArm is one received #Stream message, held to its definition (D-PROTO-6). What it says of a wrong one quotes no
// input, which may be a password.
func receivedArm(raw []byte) (arm terminalArm, err error) {
	var held any
	if err := climodel.DecodeReceivedJSON("#Stream", raw, &held); err != nil {
		return arm, callerror.Errorf("invalid", "%s", err)
	}
	return arm, json.Unmarshal(raw, &arm)
}

// sendTerminalInput sends the input of the terminal; its end ends this side of the stream, and nothing is sent after it.
// A send fails when the call is over, which the receiving side reports.
func sendTerminalInput(ctx context.Context, stream pb.Charly_RunClient, t terminal) {
	var mu sync.Mutex // a stream takes one message at a time
	ended := false
	send := func(arm terminalArm) bool {
		mu.Lock()
		defer mu.Unlock()
		return !ended && stream.Send(&pb.TerminalFrame{StreamJson: armJSON(arm)}) == nil
	}
	go func() {
		t.input(ctx, send)
		mu.Lock()
		defer mu.Unlock()
		ended = true
		_ = stream.CloseSend()
	}()
}
