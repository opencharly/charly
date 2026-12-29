package hostsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// TestAPluginGetsTheOutputOfACommandThatIsCut, before the reason it was cut for.
func TestAPluginGetsTheOutputOfACommandThatIsCut(t *testing.T) {
	for _, name := range []string{"over a socket", "built in"} {
		t.Run(name, func(t *testing.T) {
			call, cut := context.WithCancel(t.Context())
			defer cut()
			out := &firstLine{seen: cut}
			exit, err := executors(t, call)[name].Run(aCall(t), "echo first; sleep 300; echo last", "", spec.Stdio{Out: out})
			if status.Code(err) != codes.Canceled || out.said != "first\n" {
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
	if err == nil || !strings.Contains(err.Error(), "the plugin has gone") {
		t.Errorf("it ended with %v", err)
	}
}

// TestOutputAfterTheEndOfACallIsDropped: what still copies the output of a command that was cut may send after the call
// has ended.
func TestOutputAfterTheEndOfACallIsDropped(t *testing.T) {
	late := make(chan *bidiStream, 1)
	client := startBidiStream(t.Context(), func(s *bidiStream) error {
		late <- s
		return s.Send(&pb.TerminalFrame{CallId: "sent"})
	})
	if f, err := client.Recv(); err != nil || f.GetCallId() != "sent" {
		t.Fatalf("%v, %v", f, err)
	}
	if f, err := client.Recv(); err == nil {
		t.Fatalf("a message after the end: %v", f)
	}
	s := <-late
	for range 100 {
		_ = s.Send(&pb.TerminalFrame{})
	}
}
