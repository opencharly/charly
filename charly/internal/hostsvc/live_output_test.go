package hostsvc

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// firstLine calls seen once, when the first line of a command has been written to it.
type firstLine struct {
	said string
	seen func()
}

func (f *firstLine) Write(p []byte) (int, error) {
	before := strings.Contains(f.said, "\n")
	f.said += string(p)
	if !before && strings.Contains(f.said, "\n") {
		f.seen()
	}
	return len(p), nil
}

// executors are what a plugin has of core: one over a socket, and one in this process, as a built-in plugin has it.
// call is the call it serves.
func executors(t *testing.T, call context.Context) map[string]*specexec.Executor {
	t.Helper()
	server := &Server{OnVenue: func(context.Context, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
		return call, specexec.ShellExecutor{}, nil
	}}
	return map[string]*specexec.Executor{
		"over a socket": specexec.NewInProcExecutor(overASocket(t, server), "web"),
		"built in":      specexec.NewInProcExecutor(NewInProcClient(server), "web"),
	}
}

// TestAPluginGetsOutputWhenItIsWritten (D-PROTO-10): the command goes on only when the plugin has its first line, so it
// never ends when core keeps the output back.
func TestAPluginGetsOutputWhenItIsWritten(t *testing.T) {
	for name, plugin := range executors(t, t.Context()) {
		t.Run(name, func(t *testing.T) {
			goOn := filepath.Join(t.TempDir(), "go-on")
			out := &firstLine{seen: func() { _ = os.WriteFile(goOn, nil, 0o600) }}
			var errs strings.Builder
			exit, err := plugin.Run(aCall(t), "echo first; while [ ! -e "+goOn+" ]; do sleep 0.05; done; echo last; echo problem >&2; exit 3", "", spec.Stdio{Out: out, Err: &errs})
			if err != nil || exit != 3 || out.said != "first\nlast\n" || errs.String() != "problem\n" {
				t.Errorf("exit %d, error %v, stdout %q, stderr %q", exit, err, out.said, errs.String())
			}
		})
	}
}

// TestAPluginGetsTheOutputOfACommandThatIsCut, also what it says as it stops, and then the reason it was cut for.
func TestAPluginGetsTheOutputOfACommandThatIsCut(t *testing.T) {
	for _, name := range []string{"over a socket", "built in"} {
		t.Run(name, func(t *testing.T) {
			call, cut := context.WithCancel(t.Context())
			defer cut()
			out := &firstLine{seen: cut}
			exit, err := executors(t, call)[name].Run(aCall(t), "trap 'echo last; exit' TERM; echo first; while :; do sleep 0.05; done", "", spec.Stdio{Out: out})
			if status.Code(err) != codes.Canceled || out.said != "first\nlast\n" {
				t.Errorf("exit %d, error %v, stdout %q", exit, err, out.said)
			}
		})
	}
}

// takesNothing is the stream of a plugin that has gone.
type takesNothing struct{ fakeExecStream }

func (takesNothing) Send(*pb.TerminalFrame) error { return errors.New("the plugin has gone") }

// TestACommandWhoseOutputNobodyTakesEnds: it would write for ever.
func TestACommandWhoseOutputNobodyTakesEnds(t *testing.T) {
	stream := &takesNothing{fakeExecStream{ctx: aCall(t), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"yes"}, "")}}}
	err := (&Server{OnVenue: inVenue(specexec.ShellExecutor{})}).Exec(stream)
	if err == nil || !strings.Contains(err.Error(), "the plugin has gone") || strings.Contains(err.Error(), "did not run") {
		t.Errorf("it ended with %v", err)
	}
}

// watchedExec is a server that says how its `exec` ended.
type watchedExec struct {
	*Server
	ended chan error
}

func (w watchedExec) Exec(stream pb.Charly_ExecServer) error {
	err := w.Server.Exec(stream)
	w.ended <- err
	return err
}

// TestACallEndsWhenThePluginReadsNoMore (D-PROTO-8), and not before its command has: one that writes for ever, and one
// that writes nothing and has to be killed.
func TestACallEndsWhenThePluginReadsNoMore(t *testing.T) {
	was := execGrace
	t.Cleanup(func() { execGrace = was })
	execGrace = time.Second // much shorter than that of the command, so the order of the two ends is sure
	for name, c := range map[string]struct {
		socket bool
		script string
	}{
		"over a socket": {true, "exec yes"}, "built in": {false, "exec yes"},
		"over a socket, silent": {true, "while :; do sleep 0.05; done"}, "built in, silent": {false, "while :; do sleep 0.05; done"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			call, cut := context.WithCancel(t.Context())
			defer cut()
			server := watchedExec{&Server{OnVenue: func(context.Context, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
				return call, specexec.ShellExecutor{}, nil
			}}, make(chan error, 1)}
			ctx := aCall(t)
			var stream pb.Charly_ExecClient = startBidiStream(ctx, func(s *bidiStream) error { return server.Exec(s) })
			if c.socket {
				var err error
				if stream, err = overASocket(t, server).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			pid := filepath.Join(t.TempDir(), "pid")
			if err := stream.Send(inputFrame(t, "web", []string{"sh", "-c", "echo $$ > " + pid + "; trap '' TERM; echo ready; " + c.script}, "")); err != nil {
				t.Fatal(err)
			}
			if _, err := stream.Recv(); err != nil { // the command runs, and nobody reads after this
				t.Fatal(err)
			}
			cut()
			select {
			case err := <-server.ended:
				if status.Code(err) != codes.Canceled {
					t.Errorf("it ended with %v", err)
				}
			case <-ctx.Done():
				t.Fatal("it does not end")
			}
			said, err := os.ReadFile(pid)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat("/proc/" + strings.TrimSpace(string(said))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("its command is still there: %v", err)
			}
		})
	}
}

// waitsForever is the stream of a plugin that reads nothing. It says each message that begins to wait.
type waitsForever struct {
	fakeExecStream
	begins chan struct{}
}

func (w waitsForever) Send(*pb.TerminalFrame) error {
	w.begins <- struct{}{}
	<-w.ctx.Done()
	return w.ctx.Err()
}

// TestNoMessageFollowsOneThatWaits: a stream takes one at a time, so what a command writes after the grace is not sent.
func TestNoMessageFollowsOneThatWaits(t *testing.T) {
	stream := &waitsForever{fakeExecStream{ctx: t.Context()}, make(chan struct{}, 2)}
	late, giveUp := context.WithCancelCause(t.Context())
	out := (&output{stream: stream, stop: func(error) {}, late: late}).of("stdout")
	why := errors.New("the call is over")
	go func() { <-stream.begins; giveUp(why) }()
	for range 100 {
		if n, err := out.Write([]byte("a")); n != 0 || !errors.Is(err, why) {
			t.Fatalf("%d, %v", n, err)
		}
	}
	select {
	case <-stream.begins:
		t.Error("a second message was sent")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestAMessageAfterTheEndOfACallIsAnError: one of a command that was cut may still wait when the call ends.
func TestAMessageAfterTheEndOfACallIsAnError(t *testing.T) {
	late := make(chan *bidiStream, 1)
	client := startBidiStream(t.Context(), func(s *bidiStream) error {
		late <- s
		return s.Send(&pb.TerminalFrame{CallId: "sent"})
	})
	if f, err := client.Recv(); err != nil || f.GetCallId() != "sent" {
		t.Fatalf("%v, %v", f, err)
	}
	s := <-late
	for range 100 {
		if f, err := client.Recv(); f != nil || !errors.Is(err, io.EOF) {
			t.Fatalf("a message after the end: %v, %v", f, err)
		}
		if err := s.Send(&pb.TerminalFrame{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("a message is taken after the end: %v", err)
		}
	}
}

// TestACallerThatLeavesGetsWhatWasSent: each message that was taken from the server method arrives before its end does.
func TestACallerThatLeavesGetsWhatWasSent(t *testing.T) {
	for range 2000 {
		ctx, leave := context.WithCancel(t.Context())
		sent := 0
		client := startBidiStream(ctx, func(s *bidiStream) error {
			go leave()
			for s.Send(&pb.TerminalFrame{}) == nil {
				sent++
			}
			return nil
		})
		got := 0
		for {
			if _, err := client.Recv(); err != nil {
				break
			}
			got++
		}
		if got != sent {
			t.Fatalf("%d messages were taken, and %d arrived", sent, got)
		}
	}
}
