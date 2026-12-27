package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/exitcode"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// hostRunRow answers `run`: it starts the command that the key of the request names, as if somebody typed it, in a call
// of its own that ends with the caller's (D-PROTO-25). The caller is the terminal of the command.
func hostRunRow(ctx context.Context, stream pb.Charly_RunServer) error {
	first, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return callerror.Errorf("invalid", "run: the stream ended before its request")
	}
	if err != nil {
		return err
	}
	call, err := servedCall(ctx, opRun, first.GetHeaderJson())
	if err != nil {
		return err
	}
	if err := call.permit(opRun, spec.MethodPermits[opRun], ""); err != nil {
		return err
	}
	if err := hostsvc.CheckInput(opRun, first.GetInputJson()); err != nil {
		return callerror.Errorf("invalid", "run: %s", err)
	}
	var header spec.CallHeader
	if err := json.Unmarshal(first.GetHeaderJson(), &header); err != nil {
		return callerror.Errorf("invalid", "run: the call header: %s", err)
	}
	command, err := commandOfKey(header.Key)
	if err != nil {
		return err
	}
	ctx, end := call.within(ctx)
	defer end()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	err = command.start(context.WithValue(ctx, terminalKey{}, terminalOfCaller(stream, stop)), first.GetInputJson())
	if ctx.Err() != nil {
		return fmt.Errorf("run: %w", context.Cause(ctx))
	}
	status := 0
	if exit, ok := errors.AsType[*exitcode.ExitCodeError](err); ok {
		status = exit.Code
	} else if err != nil {
		return err
	}
	return sendArm(stream, terminalArm{Exit: &terminalExit{ExitStatus: status}})
}

// commandOfKey is the command that a key names, of those somebody can type here.
func commandOfKey(key spec.Key) (pluginCommand, error) {
	role, word, _ := strings.Cut(string(key), ":")
	if role != string(ClassCommand) {
		return pluginCommand{}, callerror.Errorf("invalid", "run: %s is the key of no command", key)
	}
	project, _, err := projectOfCommands()
	if err != nil {
		return pluginCommand{}, fmt.Errorf("run: %w", err)
	}
	served, ok := project.commands()[word]
	if !ok {
		return pluginCommand{}, callerror.Errorf("not_found", "run: no plugin serves the command %q", typedName(word))
	}
	return pluginCommand{commandServing: served, word: word}, nil
}

// start runs the command for a plugin, with the arguments of its request by name.
func (c pluginCommand) start(ctx context.Context, request []byte) error {
	if c.Err != nil {
		return callerror.Errorf("unmet", "run: command %q %s", typedName(c.word), c.Err)
	}
	definition, err := definedCommand(c.Plugin, c.word)
	if err != nil {
		return callerror.Errorf("unmet", "run: %s", err)
	}
	var in spec.RunInput
	if err := decodeExact(request, &in); err != nil {
		return callerror.Errorf("invalid", "run: %s", err)
	}
	call, err := definition.started(in.Config)
	if err != nil {
		return callerror.Errorf("invalid", "run: command %q: %s", typedName(c.word), err)
	}
	if info, err := os.Stat(string(in.Directory)); err != nil || !info.IsDir() {
		return callerror.Errorf("invalid", "run: %s is no directory", in.Directory)
	}
	call.Format = in.Format
	return c.run(ctx, call, string(in.Directory))
}

// sendArm sends one #Stream message, from either side of a call.
func sendArm(stream interface{ Send(*pb.TerminalFrame) error }, arm terminalArm) error {
	raw, _ := json.Marshal(arm) // numbers and bytes, which JSON always has a form for
	return stream.Send(&pb.TerminalFrame{StreamJson: raw})
}

// terminalOfCaller is the terminal of a command that a plugin started: the frames of its request. One that no caller
// sends ends the command by stop.
func terminalOfCaller(stream pb.Charly_RunServer, stop context.CancelCauseFunc) terminal {
	input := func(_ context.Context, send func(terminalArm) bool) {
		for {
			frame, err := stream.Recv()
			if err != nil { // the end of the input, or of the call
				return
			}
			arm, err := receivedArm(frame.GetStreamJson())
			if err == nil && arm.Resize == nil && (arm.Chunk == nil || arm.Chunk.Stream != "stdin") {
				err = callerror.Errorf("invalid", "#Stream: a caller sends `stdin` and the size of its window, and nothing else")
			}
			if err != nil {
				stop(fmt.Errorf("run: %w", err))
				return
			}
			if !send(arm) {
				return
			}
		}
	}
	return terminal{input: input, out: frameWriter{stream, "stdout"}, err: frameWriter{stream, "stderr"}}
}

// frameWriter sends what is written to it as one stream of a command's output. One goroutine writes to both of a command,
// because a stream takes one message at a time.
type frameWriter struct {
	stream pb.Charly_RunServer
	name   string
}

func (w frameWriter) Write(data []byte) (int, error) {
	return len(data), sendArm(w.stream, terminalArm{Chunk: &terminalChunk{Stream: w.name, Data: data}})
}
