package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/exitcode"
	"github.com/opencharly/spec/proc"
	pb "github.com/opencharly/spec/proto"
	"golang.org/x/term"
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

// openTerminal is a terminal: the side of the person, and that of the programs. It has no size yet.
func openTerminal(t *testing.T) (person, programs *os.File) {
	t.Helper()
	person, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = person.Close() })
	var number, locked int32
	terminalControl(t, person, syscall.TIOCGPTN, unsafe.Pointer(&number))
	terminalControl(t, person, syscall.TIOCSPTLCK, unsafe.Pointer(&locked))
	if programs, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = programs.Close() })
	return person, programs
}

// terminalSize is the size of a window as the kernel has it.
type terminalSize struct{ Row, Col, X, Y uint16 }

func terminalControl(t *testing.T, of *os.File, request uintptr, value unsafe.Pointer) {
	t.Helper()
	if _, _, failed := syscall.Syscall(syscall.SYS_IOCTL, of.Fd(), request, uintptr(value)); failed != 0 {
		t.Fatal(failed)
	}
}

// standardFiles makes in and out the input and the output of this process for the test.
func standardFiles(t *testing.T, in, out *os.File) {
	t.Helper()
	wasIn, wasOut := os.Stdin, os.Stdout
	t.Cleanup(func() { os.Stdin, os.Stdout = wasIn, wasOut })
	os.Stdin, os.Stdout = in, out
}

// The size is that of the window of the output, and there is none where the input or the output is no terminal, or it has
// no size (D-PROTO-26).
func TestTheWindowIsThatOfTheOutput(t *testing.T) {
	_, window := openTerminal(t)
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	standardFiles(t, window, window)
	for _, size := range []terminalSize{{}, {Row: 24}, {Col: 80}, {Row: 24, Col: 80}} {
		terminalControl(t, window, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
		got := windowSize()
		if whole := size.Row > 0 && size.Col > 0; whole != (got != nil) || whole && *got != (terminalResize{Height: 24, Width: 80}) {
			t.Errorf("the window of %v: %v", size, got)
		}
	}
	for name, files := range map[string][2]*os.File{"output": {window, file}, "input": {file, window}} {
		os.Stdin, os.Stdout = files[0], files[1]
		if got := windowSize(); got != nil {
			t.Errorf("the window where the %s is a file: %v", name, got)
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

// keysPlugin is the command x, whose row says whether it is interactive. It sends what it gets to got, says it is there,
// and ends with a chunk of input that holds something.
func keysPlugin(t *testing.T, interactive bool, got chan<- string) pluginCommand {
	t.Helper()
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-x:v1": withCommands(fmt.Sprintf("// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"30s\", interactive: %t, argument: close({})}\n", interactive), "x:\n  module: example.com/x\n  provide: {subcommand: {x: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {x: '@github.com/opencharly/plugin-x:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	running(t, "github.com/opencharly/plugin-x@v1", overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		for {
			frame, err := stream.Recv()
			if err != nil {
				return err
			}
			var arm terminalArm
			if len(frame.GetStreamJson()) == 0 {
				continue // the request
			}
			if err := json.Unmarshal(frame.GetStreamJson(), &arm); err != nil {
				return err
			}
			got <- string(frame.GetStreamJson())
			if arm.Chunk != nil && len(arm.Chunk.Data) > 0 {
				for _, frame := range []string{`{"chunk":{"stream":"stdout","data":"YQpi"}}`, `{"exit":{"exit_status":0}}`} { // "a\nb"
					if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(frame)}); err != nil {
						return err
					}
				}
				return nil
			}
		}
	}}), "subcommand:x", "run")
	command, ok := parsedCommand(t, r, "x")
	if !ok {
		t.Fatal("x is not in the grammar")
	}
	return command
}

// inOwnSession runs the test once more, as a process that can control a terminal, and says whether this is that process.
func inOwnSession(t *testing.T) bool {
	t.Helper()
	const here = "CHARLY_TEST_OWN_SESSION"
	if os.Getenv(here) != "" {
		signal.Ignore(syscall.SIGHUP) // from the terminal it lets go of at its end
		return true
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	again := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^"+strings.ReplaceAll(t.Name(), "/", "$/^")+"$")
	again.Env = append(os.Environ(), here+"=1", "TMPDIR="+t.TempDir())
	again.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if out, err := again.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Errorf("%v\n%s", err, out)
	}
	return false
}

// controlledTerminal is a terminal of 24 lines and 80 columns that this process controls.
func controlledTerminal(t *testing.T) (person, window *os.File) {
	t.Helper()
	person, window = sizedTerminal(t)
	terminalControl(t, window, syscall.TIOCSCTTY, nil)
	return person, window
}

// sizedTerminal is a terminal of 24 lines and 80 columns that controls no process.
func sizedTerminal(t *testing.T) (person, window *os.File) {
	t.Helper()
	person, window = openTerminal(t)
	terminalControl(t, window, syscall.TIOCSWINSZ, unsafe.Pointer(&terminalSize{Row: 24, Col: 80}))
	return person, window
}

// toTheBackground gives the terminal that controls this process to another process group.
func toTheBackground(t *testing.T, window *os.File) {
	t.Helper()
	other := exec.CommandContext(t.Context(), "sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	group := int32(other.Process.Pid)
	terminalControl(t, window, syscall.TIOCSPGRP, unsafe.Pointer(&group))
}

// stateOf is how window treats what is typed.
func stateOf(t *testing.T, window *os.File) *term.State {
	t.Helper()
	is, err := term.GetState(int(window.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return is
}

// TestACommandGetsTheKeysOfItsTerminal (D-PROTO-26): one that says so gets each key at once, Ctrl-C too, none is shown,
// and what it writes is passed on unchanged. Any other gets a line when it is complete. Without a terminal both get an
// empty chunk first. The terminal is afterwards what it was.
func TestACommandGetsTheKeysOfItsTerminal(t *testing.T) {
	const size, none = `{"resize":{"height":24,"width":80}}`, `{"chunk":{"stream":"stdin","data":""}}`
	const keys, line = `{"chunk":{"stream":"stdin","data":"A2E="}}`, `{"chunk":{"stream":"stdin","data":"bHMK"}}` // Ctrl-C and a; ls and Enter
	for name, c := range map[string]struct {
		interactive, piped, foreign bool // foreign is a terminal that does not control charly, as under `su -c`
		types                       string
		first, then, shown          string
	}{
		"it takes keys":                     {true, false, false, "\x03a", size, keys, "a\nb"},
		"it takes keys of a foreign window": {true, false, true, "\x03a", size, keys, "a\nb"},
		"it takes lines":                    {false, false, false, "ls\n", size, line, "ls\r\na\r\nb"},
		"it takes keys from a pipe":         {true, true, false, "\x03a", none, keys, "a\r\nb"},
		"it takes lines from a pipe":        {false, true, false, "\x03a", none, keys, "a\r\nb"},
	} {
		t.Run(name, func(t *testing.T) {
			if !inOwnSession(t) {
				return
			}
			got := make(chan string, 8)
			command := keysPlugin(t, c.interactive, got)
			open := controlledTerminal
			if c.foreign {
				open = sizedTerminal
			}
			person, window := open(t)
			in, types := window, person
			if c.piped {
				var err error
				if in, types, err = os.Pipe(); err != nil {
					t.Fatal(err)
				}
				defer func() { _, _ = in.Close(), types.Close() }()
			}
			standardFiles(t, in, window)
			was := stateOf(t, window)
			ctx, cancel := context.WithTimeout(typedHere(t), 20*time.Second)
			defer cancel()
			ended := make(chan error, 1)
			go func() { ended <- dispatchCommand(ctx, command, "text") }()
			select {
			case first := <-got:
				if first != c.first {
					t.Errorf("the first message is %s, want %s", first, c.first)
				}
			case err := <-ended:
				t.Fatalf("it ended before it got anything: %v", err)
			}
			if _, err := io.WriteString(types, c.types); err != nil {
				t.Fatal(err)
			}
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			if then := <-got; then != c.then {
				t.Errorf("then it got %s, want %s", then, c.then)
			}
			if _, err := io.WriteString(window, "$"); err != nil { // the end of what is shown
				t.Fatal(err)
			}
			if shown, err := bufio.NewReader(person).ReadString('$'); err != nil || shown != c.shown+"$" {
				t.Errorf("the person sees %q, %v, want %q", shown, err, c.shown)
			}
			if is := stateOf(t, window); !reflect.DeepEqual(is, was) {
				t.Errorf("the terminal is %v, and was %v", is, was)
			}
		})
	}
}

// TestACommandThatWritesToAFileHasNoKeys (D-PROTO-26): it has no window, so it gets lines, and they are shown.
func TestACommandThatWritesToAFileHasNoKeys(t *testing.T) {
	if !inOwnSession(t) {
		return
	}
	got := make(chan string, 8)
	command := keysPlugin(t, true, got)
	person, window := controlledTerminal(t)
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	standardFiles(t, window, file)
	ctx, cancel := context.WithTimeout(typedHere(t), 20*time.Second)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- dispatchCommand(ctx, command, "text") }()
	first := <-got
	if _, err := io.WriteString(person, "ls\r"); err != nil { // Enter, which a line ends with as \n
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	then := <-got
	if wrote, err := os.ReadFile(file.Name()); err != nil || first != `{"chunk":{"stream":"stdin","data":""}}` || then != `{"chunk":{"stream":"stdin","data":"bHMK"}}` || string(wrote) != "a\nb" {
		t.Errorf("it got %s and %s, and wrote %q, %v", first, then, wrote, err)
	}
}

// TestACommandInTheBackgroundLeavesTheTerminalAlone (D-PROTO-26): the kernel stops a process that changes it from there.
func TestACommandInTheBackgroundLeavesTheTerminalAlone(t *testing.T) {
	if !inOwnSession(t) {
		return
	}
	got := make(chan string, 8)
	command := keysPlugin(t, true, got)
	_, window := controlledTerminal(t)
	standardFiles(t, window, window)
	toTheBackground(t, window)
	was := stateOf(t, window)
	err := dispatchCommand(typedHere(t), command, "text") // its input ends at once
	if first := <-got; first != `{"resize":{"height":24,"width":80}}` {
		t.Errorf("the first message is %s; it ended with %v", first, err)
	}
	if is := stateOf(t, window); !reflect.DeepEqual(is, was) {
		t.Errorf("the terminal is %v and was %v", is, was)
	}
}

// TestAStartedCommandHasNoKeysOfThisTerminal (D-PROTO-26): the terminal of a command that a plugin started is its caller.
func TestAStartedCommandHasNoKeysOfThisTerminal(t *testing.T) {
	if !inOwnSession(t) {
		return
	}
	got := make(chan string, 1)
	command := keysPlugin(t, true, got)
	_, window := controlledTerminal(t)
	standardFiles(t, window, window)
	was := stateOf(t, window)
	var out bytes.Buffer
	caller := terminal{input: func(_ context.Context, send func(terminalArm) bool) {
		if is, err := term.GetState(int(window.Fd())); err != nil || !reflect.DeepEqual(is, was) {
			t.Errorf("while it runs, the terminal of this process is %v, %v, and was %v", is, err, was)
		}
		send(terminalArm{Chunk: &terminalChunk{Stream: "stdin", Data: []byte("a")}})
	}, out: &out, err: &out}
	ctx, cancel := context.WithTimeout(context.WithValue(typedHere(t), terminalKey{}, caller), 20*time.Second)
	defer cancel()
	if err := dispatchCommand(ctx, command, "text"); err != nil {
		t.Fatal(err)
	}
	if first := <-got; first != `{"chunk":{"stream":"stdin","data":"YQ=="}}` || out.String() != "a\nb" {
		t.Errorf("it got %s and wrote %q", first, &out)
	}
}

// TestTheKeysAreGivenBack (D-PROTO-26): also after a panic, and never taken once a signal ends charly, in whichever order
// the two come.
func TestTheKeysAreGivenBack(t *testing.T) {
	_, window := sizedTerminal(t)
	standardFiles(t, window, window)
	was := stateOf(t, window)
	asItWas := func(when string) {
		t.Helper()
		if is := stateOf(t, window); !reflect.DeepEqual(is, was) {
			t.Fatalf("%s the terminal is %v, and was %v", when, is, was)
		}
	}
	func() {
		defer func() { _ = recover() }()
		_ = new(keysOfTerminal).during(t.Context(), func() error {
			if reflect.DeepEqual(stateOf(t, window), was) {
				t.Error("it does not have the keys")
			}
			panic("the call")
		})
	}()
	asItWas("after a panic")
	var stopped keysOfTerminal
	if err := stopped.take(); err != nil {
		t.Fatal(err)
	}
	if err := stopped.giveBack(); err != nil {
		t.Fatal(err)
	}
	if err := stopped.again(); err != nil {
		t.Error(err)
	}
	asItWas("when the process goes on after the call")
	new(keysOfTerminal).end()
	asItWas("when nobody took the keys")
	for range 500 {
		var keys keysOfTerminal
		ended := make(chan struct{})
		go func() { keys.end(); close(ended) }()
		if err := keys.take(); err != nil {
			t.Fatal(err)
		}
		<-ended
		asItWas("after its end")
		if err := keys.take(); err != nil {
			t.Fatal(err)
		}
		asItWas("taken after its end")
		if err := keys.giveBack(); err != nil { // as the call does that the signal ended
			t.Fatal(err)
		}
	}
}

// TestWhatCoreSaysWhileTheKeysAreTaken begins each line in the first column.
func TestWhatCoreSaysWhileTheKeysAreTaken(t *testing.T) {
	person, window := sizedTerminal(t)
	standardFiles(t, window, window)
	was := os.Stderr
	defer func() { os.Stderr = was }()
	os.Stderr = window
	says := func(want string) {
		t.Helper()
		if n, err := (invocationLog{}).Write([]byte("a\nb\n")); n != 4 || err != nil {
			t.Errorf("%d, %v", n, err)
		}
		got := make([]byte, len(want))
		if _, err := io.ReadFull(person, got); err != nil || string(got) != want {
			t.Errorf("the screen gets %q, %v, want %q", got, err, want)
		}
	}
	says("a\r\nb\r\n") // the terminal does it itself
	err := typedKeys.with(func() error {
		says("a\r\nb\r\n")
		file, err := os.Create(filepath.Join(t.TempDir(), "log"))
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		os.Stderr = file
		if _, err := (invocationLog{}).Write([]byte("a\n")); err != nil {
			return err
		}
		if got, err := os.ReadFile(file.Name()); string(got) != "a\n" || err != nil {
			t.Errorf("a file gets %q, %v", got, err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// TestTheFirstSizeIsTheOneFromWhichChangesAreHeard, so none in between is missed.
func TestTheFirstSizeIsTheOneFromWhichChangesAreHeard(t *testing.T) {
	width := 80
	size := func() *terminalResize {
		width++
		return &terminalResize{Height: 24, Width: width}
	}
	typedInput(strings.NewReader(""), size)(t.Context(), func(arm terminalArm) bool {
		if arm.Resize == nil || arm.Resize.Width != 82 {
			t.Errorf("%+v", arm)
		}
		return true
	})
}

// TestAWindowThatChangesDuringTheFirstMessage is not missed.
func TestAWindowThatChangesDuringTheFirstMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	changed := make(chan struct{})
	in := readerFunc(func([]byte) (int, error) {
		select {
		case <-changed:
		case <-ctx.Done():
			t.Error("the new size was not sent")
		}
		return 0, io.EOF
	})
	first := true
	typedInput(in, func() *terminalResize { return &terminalResize{Height: 24, Width: 80} })(ctx, func(terminalArm) bool {
		if !first {
			close(changed)
			return false
		}
		first = false
		heard := make(chan os.Signal, 1)
		signal.Notify(heard, syscall.SIGWINCH)
		defer signal.Stop(heard)
		if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
			t.Error(err)
		}
		<-heard
		return true
	})
}

// TestATerminalThatCannotBeChangedIsAnError, before the call and after it.
func TestATerminalThatCannotBeChangedIsAnError(t *testing.T) {
	_, window := sizedTerminal(t)
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	standardFiles(t, file, window)
	called := func() error { t.Error("the command runs"); return nil }
	if err := new(keysOfTerminal).with(called); err == nil || !strings.HasPrefix(err.Error(), "the terminal: ") {
		t.Errorf("the keys are not taken: %v", err)
	}
	os.Stdin = window
	why := errors.New("the call")
	lost := func() error { os.Stdin = file; return why }
	if err := new(keysOfTerminal).with(lost); !errors.Is(err, why) || !strings.Contains(err.Error(), "\nthe terminal: ") {
		t.Errorf("the keys are not given back: %v", err)
	}
}

// TestAShellKeepsTheTerminalItTook (D-PROTO-26): a call that goes on and ends in the background
// changes nothing, and is not stopped.
func TestAShellKeepsTheTerminalItTook(t *testing.T) {
	if !inOwnSession(t) {
		return
	}
	_, window := controlledTerminal(t)
	standardFiles(t, window, window)
	shells := stateOf(t, window)
	var keys keysOfTerminal
	if err := keys.during(t.Context(), func() error {
		if err := term.Restore(int(window.Fd()), shells); err != nil {
			return err
		}
		toTheBackground(t, window)
		return keys.again() // as after a stop, when the shell has it go on there
	}); err != nil {
		t.Fatal(err)
	}
	if is := stateOf(t, window); !reflect.DeepEqual(is, shells) {
		t.Errorf("the terminal is %v, and the shell has it as %v", is, shells)
	}
}

// TestASignalLeavesTheTerminalAsItWas (D-PROTO-26): charly that is ended while a command takes the keys gives them back,
// before its plugins stop.
func TestASignalLeavesTheTerminalAsItWas(t *testing.T) {
	const child = "CHARLY_TEST_TAKES_KEYS"
	if os.Getenv(child) != "" {
		endAtSignals()
		got := make(chan string, 1)
		command, was := keysPlugin(t, true, got), stateOf(t, os.Stdin)
		until, done := proc.UntilSignal(t.Context()) // a command elsewhere takes its time, and the terminal does not wait
		go func() {
			<-until.Done()
			for !reflect.DeepEqual(stateOf(t, os.Stdin), was) {
				time.Sleep(time.Millisecond)
			}
			done()
		}()
		go func() {
			<-got
			if _, err := (invocationLog{}).Write([]byte("nobody reads this")); err == nil {
				os.Exit(1)
			}
			_ = os.NewFile(3, "ready").Close()
		}()
		t.Fatal(dispatchCommand(typedHere(t), command, "text"))
	}
	for name, c := range map[string]struct {
		sent syscall.Signal
		ends func(syscall.WaitStatus) bool
	}{
		"SIGTERM": {syscall.SIGTERM, func(s syscall.WaitStatus) bool { return s.Signal() == syscall.SIGTERM }},
		"SIGQUIT": {syscall.SIGQUIT, func(s syscall.WaitStatus) bool { return s.ExitStatus() == 2 }}, // with the stacks
	} {
		t.Run(name, func(t *testing.T) { endsAtASignal(t, child, c.sent, c.ends) })
	}
}

func endsAtASignal(t *testing.T, child string, sent syscall.Signal, ends func(syscall.WaitStatus) bool) {
	_, window := sizedTerminal(t)
	was := stateOf(t, window)
	taken, ready, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	reads, nobody, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nobody.Close() }()
	_ = reads.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	charly := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestASignalLeavesTheTerminalAsItWas$")
	charly.Env = append(os.Environ(), child+"=1", "TMPDIR="+t.TempDir())
	charly.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	charly.Stdin, charly.Stdout, charly.Stderr, charly.ExtraFiles = window, window, nobody, []*os.File{ready}
	if err := charly.Start(); err != nil {
		t.Fatal(err)
	}
	_ = ready.Close()
	_, _ = io.ReadAll(taken) // until the command has its terminal, or charly has ended
	if reflect.DeepEqual(stateOf(t, window), was) {
		t.Fatal("the command does not have the keys")
	}
	for _, sig := range []syscall.Signal{syscall.SIGSTOP, syscall.SIGCONT} { // a shell sets the terminal up in between
		if err := charly.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		if sig == syscall.SIGSTOP {
			if err := term.Restore(int(window.Fd()), was); err != nil {
				t.Fatal(err)
			}
		}
	}
	for ctx.Err() == nil && reflect.DeepEqual(stateOf(t, window), was) {
		time.Sleep(time.Millisecond)
	}
	if err := charly.Process.Signal(sent); err != nil {
		t.Fatal(err)
	}
	_ = charly.Wait()
	if how, ok := charly.ProcessState.Sys().(syscall.WaitStatus); !ok || !ends(how) {
		t.Errorf("charly ended with %v", charly.ProcessState)
	}
	if is := stateOf(t, window); !reflect.DeepEqual(is, was) {
		t.Errorf("the terminal is %v and was %v", is, was)
	}
}
