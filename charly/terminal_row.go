package main

import (
	"bytes"
	"cmp"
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
	"github.com/opencharly/spec/proc"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"golang.org/x/term"
)

// terminal is where the input of a command comes from and its output goes (D-PROTO-10).
type terminal struct {
	// input sends what is typed and the window's size, in their order, and returns when the input has ended. Its first
	// message says whether there is a window (D-PROTO-26).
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

// keysOfTerminal hands each key of the terminal of this process on as it is typed, Ctrl-C too, and shows none
// (D-PROTO-26).
type keysOfTerminal struct {
	mu   sync.Mutex
	was  *term.State // how the terminal was before its keys were taken; nil while they are not
	over bool        // a signal ends this process, so nobody takes them any more
}

// typedKeys are taken for the command that somebody typed. endAtSignals gives them back when a signal ends charly.
var typedKeys keysOfTerminal

// during takes the keys for as long as call runs, and leaves the terminal as it was. For a command that a plugin
// started it takes none, because the caller hands on what it gets, and none where there is no window.
func (k *keysOfTerminal) during(ctx context.Context, call func() error) error {
	if _, called := ctx.Value(terminalKey{}).(terminal); called || windowSize() == nil {
		return call()
	}
	return k.with(call)
}

func (k *keysOfTerminal) with(call func() error) (err error) {
	if err := k.take(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, k.giveBack()) }()
	return call()
}

// take changes nothing in the background, because the kernel stops a process that changes its terminal from there. While
// the keys are taken, a write to a standard error that nobody reads is an error: it would end the program at once.
func (k *keysOfTerminal) take() (err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.over || proc.IsBackgroundTerminal(os.Stdin) {
		return nil
	}
	if k.was, err = term.MakeRaw(int(os.Stdin.Fd())); err != nil {
		return fmt.Errorf("the terminal: %w", err)
	}
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	return nil
}

// again takes the keys after a stop, in which the shell has set the terminal up for itself.
func (k *keysOfTerminal) again() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.was == nil || proc.IsBackgroundTerminal(os.Stdin) {
		return nil
	}
	_, err := term.MakeRaw(int(os.Stdin.Fd()))
	return err
}

// giveBack leaves the terminal to a shell that has taken it meanwhile and set it up for itself.
func (k *keysOfTerminal) giveBack() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	was := k.was
	if k.was = nil; was == nil {
		return nil
	}
	signal.Reset(syscall.SIGPIPE)
	if proc.IsBackgroundTerminal(os.Stdin) {
		return nil
	}
	if err := term.Restore(int(os.Stdin.Fd()), was); err != nil {
		return fmt.Errorf("the terminal: %w", err)
	}
	return nil
}

// end gives the keys back for good.
func (k *keysOfTerminal) end() {
	k.mu.Lock()
	k.over = true
	k.mu.Unlock()
	_ = k.giveBack()
}

// hear gives the keys back at a signal that ends this process, before anything else that may take its time, and takes
// them again when the process goes on after a stop. SIGQUIT still ends it with the stacks of its goroutines.
func (k *keysOfTerminal) hear() {
	until, done := proc.UntilSignal(context.Background())
	go func() {
		<-until.Done()
		k.end()
		done()
	}()
	heard := make(chan os.Signal, 2)
	signal.Notify(heard, syscall.SIGCONT)
	if !signal.Ignored(syscall.SIGQUIT) {
		signal.Notify(heard, syscall.SIGQUIT)
	}
	go func() {
		for sig := range heard {
			if sig == syscall.SIGCONT {
				_ = k.again() // it was possible before, and giveBack says when the terminal is gone
				continue
			}
			k.end()
			signal.Reset(sig)
			_ = syscall.Kill(syscall.Getpid(), syscall.SIGQUIT)
		}
	}()
}

// logLine is what this process says itself on its standard error, as a terminal shows it while its keys are taken: then
// the end of a line does not go back to the first column by itself.
func (k *keysOfTerminal) logLine(b []byte) []byte {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.was == nil || !term.IsTerminal(int(os.Stderr.Fd())) {
		return b
	}
	return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
}

// hostTerminal is the terminal of this process. A read from the terminal by a process in its background fails
// instead of stopping the process, so such a command gets no input.
func hostTerminal() terminal {
	signal.Ignore(syscall.SIGTTIN)
	return terminal{input: typedInput(os.Stdin, windowSize), out: os.Stdout, err: os.Stderr}
}

// windowSize is the size of the window of this process, nil when there is none: its input and its output are both one
// (D-PROTO-26).
func windowSize() *terminalResize {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	width, height, _ := term.GetSize(int(os.Stdout.Fd())) // none where it fails
	if width == 0 || height == 0 {
		return nil
	}
	return &terminalResize{Height: height, Width: width}
}

// typedInput is the input of a command that somebody types: the size of its window and each change of it, or an empty
// chunk where there is no window, and then what is read from in.
func typedInput(in io.Reader, size func() *terminalResize) func(context.Context, func(terminalArm) bool) {
	return func(ctx context.Context, send func(terminalArm) bool) {
		if now := size(); now != nil {
			changed := make(chan os.Signal, 1)
			signal.Notify(changed, syscall.SIGWINCH)
			send(terminalArm{Resize: cmp.Or(size(), now)}) // the size from when its changes are heard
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
		} else {
			send(terminalArm{Chunk: &terminalChunk{Stream: "stdin", Data: []byte{}}})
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
