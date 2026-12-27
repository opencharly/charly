package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/exitcode"
	"github.com/opencharly/spec/spec"
)

// hostRunRow answers `run`: it starts the command that key names, as if somebody typed it, in a call of its own that ends
// with the caller's (D-PROTO-25). The caller is the terminal of the command.
func hostRunRow(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
	call, err := servedCall(ctx, opRun, headerJSON)
	if err != nil {
		return err
	}
	if err := call.permit(opRun, spec.MethodPermits[opRun], ""); err != nil {
		return err
	}
	if err := hostsvc.CheckInput(opRun, payload); err != nil {
		return callerror.Errorf("invalid", "run: %s", err)
	}
	command, err := commandOfKey(spec.Key(key))
	if err != nil {
		return err
	}
	ctx, end := call.within(ctx)
	defer end()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	err = command.start(context.WithValue(ctx, terminalKey{}, terminalOfCaller(term, stop)), payload)
	if ctx.Err() != nil {
		return fmt.Errorf("run: %w", context.Cause(ctx))
	}
	status := 0
	if exit, ok := errors.AsType[*exitcode.ExitCodeError](err); ok {
		status = exit.Code
	} else if err != nil {
		return err
	}
	return term.Send(armJSON(terminalArm{Exit: &terminalExit{ExitStatus: status}}))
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
	if err := inProjectOfCall(string(in.Directory)); err != nil {
		return callerror.Errorf("invalid", "run: %s", err)
	}
	call.Format = in.Format
	return c.run(ctx, call, string(in.Directory))
}

// inProjectOfCall refuses a directory of another project than the one of this process, which is the project of all its
// calls: their commands come from it, and its root is the `repo_root` of each (D-PROTO-16, D-PROTO-25).
func inProjectOfCall(directory string) error {
	here, unknown := os.Getwd()
	own, unread := projectRoot(here)
	of, unreadOther := projectRoot(directory)
	if err := errors.Join(unknown, unread, unreadOther); err != nil {
		return err
	}
	ownRoot, _ := os.Stat(own) // nothing outside a project, which is the same file as no other
	ofRoot, _ := os.Stat(of)
	if own == of || os.SameFile(ownRoot, ofRoot) {
		return nil
	}
	return fmt.Errorf("%s is in the project %q, and the call is one of %q", directory, of, own)
}

// terminalOfCaller is the terminal of a command that a plugin started: the messages of its request. One that no caller
// sends ends the command by stop.
func terminalOfCaller(term *hostsvc.Terminal, stop context.CancelCauseFunc) terminal {
	input := func(_ context.Context, send func(terminalArm) bool) {
		for {
			raw, err := term.Next()
			if errors.Is(err, io.EOF) {
				return
			}
			var arm terminalArm
			if err == nil {
				arm, err = receivedArm(raw)
			}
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
	return terminal{input: input, out: callerWriter{term, "stdout"}, err: callerWriter{term, "stderr"}}
}

// callerWriter sends what is written to it as one stream of a command's output. One goroutine writes to both of a
// command, because a stream takes one message at a time.
type callerWriter struct {
	term *hostsvc.Terminal
	name string
}

func (w callerWriter) Write(data []byte) (int, error) {
	return len(data), w.term.Send(armJSON(terminalArm{Chunk: &terminalChunk{Stream: w.name, Data: data}}))
}
