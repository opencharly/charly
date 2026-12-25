package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/exitcode"
	pb "github.com/opencharly/spec/proto"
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
	if term.size == nil {
		term.size = func() *terminalResize { return nil }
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
	}, terminal{in: strings.NewReader(""), out: &out, err: &errOut})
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
	}, terminal{in: strings.NewReader(input), size: func() *terminalResize { return &terminalResize{Height: 40, Width: 120} }})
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

// A command that ends while its input is still open ends the call.
func TestACommandDoesNotWaitForItsInput(t *testing.T) {
	in, open := io.Pipe()
	t.Cleanup(func() { _ = open.Close() })
	err := runOn(t, func(stream pb.Charly_RunServer) error {
		return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
	}, terminal{in: in})
	if err != nil {
		t.Fatal(err)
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
		}, terminal{in: strings.NewReader(""), out: io.Discard, err: io.Discard})
		if err == nil {
			t.Errorf("%s: the call succeeded", name)
		}
	}
}
