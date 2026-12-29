package hostsvc

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
)

// aPluginOf is the executor a plugin has of a venue on this machine, with core at the other end of a socket.
func aPluginOf(t *testing.T) (*specexec.Executor, context.Context) {
	t.Helper()
	return specexec.NewInProcExecutor(overASocket(t, &Server{OnVenue: inVenue(specexec.ShellExecutor{})}), "web"), aCall(t)
}

// overASocket is server as the client of a plugin process has it.
func overASocket(t *testing.T, server pb.CharlyServer) pb.CharlyClient {
	t.Helper()
	dir, err := os.MkdirTemp("", "s") // t.TempDir has the name of the test in it, and a socket's path is at most 107 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	host := grpc.NewServer()
	pb.RegisterCharlyServer(host, server)
	go func() { _ = host.Serve(listener) }()
	t.Cleanup(host.Stop)
	conn, err := grpc.NewClient("unix:"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewCharlyClient(conn)
}

// aCall is the context of a call that a plugin serves.
func aCall(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return specexec.ContextWithCallHeader(ctx, specexec.CallHeader{
		CallID: "0123456789abcdef0123456789abcdef", Key: "kind:pod", Deadline: "30s", Grace: "10s",
		Project: "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	})
}

// TestACommandReadsWhatThePluginSends, up to its end, also when that is more than an argument may be (D-PROTO-10). It
// does not have to: a command that ends before its input does keeps its own status.
func TestACommandReadsWhatThePluginSends(t *testing.T) {
	plugin, ctx := aPluginOf(t)
	for _, c := range []struct {
		script string
		input  int
		stdout string
		exit   int
	}{{"wc -c; exit 3", 1 << 20, "1048576", 3}, {"wc -c", 0, "0", 0}, {"head -c 3; exit 7", 1 << 20, "xxx", 7}} {
		stdout, stderr, exit, err := plugin.RunCaptureInput(ctx, c.script, "", strings.NewReader(strings.Repeat("x", c.input)))
		if err != nil || strings.TrimSpace(stdout) != c.stdout || stderr != "" || exit != c.exit {
			t.Errorf("%s, of %d bytes: stdout %q, stderr %q, exit %d, error %v", c.script, c.input, stdout, stderr, exit, err)
		}
	}
}

// TestACommandWithoutInputHasAnEmptyOne: the plugin does not end its side of the stream, and the command does not wait
// for it.
func TestACommandWithoutInputHasAnEmptyOne(t *testing.T) {
	plugin, ctx := aPluginOf(t)
	if stdout, stderr, exit, err := plugin.RunCapture(ctx, "wc -c"); err != nil || strings.TrimSpace(stdout) != "0" || exit != 0 {
		t.Errorf("stdout %q, stderr %q, exit %d, error %v", stdout, stderr, exit, err)
	}
}

// TestACommandThatCannotStartIsAnError: it has no status, so the plugin gets the reason (D-PROTO-7).
func TestACommandThatCannotStartIsAnError(t *testing.T) {
	plugin, ctx := aPluginOf(t)
	_, _, exit, err := plugin.RunCapture(ctx, ": "+strings.Repeat("x", 200<<10))
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "argument list too long") {
		t.Errorf("exit %d, error %v", exit, err)
	}
}

// aStream is the messages of a plugin, and the end of its side after them.
type aStream struct{ *fakeExecStream }

func (s aStream) Recv() (*pb.TerminalFrame, error) {
	if len(s.toRecv) == 0 {
		return nil, io.EOF
	}
	return s.fakeExecStream.Recv()
}

// TestAMessageThatIsNoInputEndsTheCommand (D-PROTO-6): one after a first message that announces no input, and one that
// is no chunk of stdin.
func TestAMessageThatIsNoInputEndsTheCommand(t *testing.T) {
	const announced, more = `{"chunk":{"stream":"stdin","data":""}}`, `{"chunk":{"stream":"stdin","data":"aGk="}}`
	for _, messages := range [][]string{
		{"", more},
		{"", `{"resize":{"height":1,"width":1}}`},
		{`{"resize":{"height":1,"width":1}}`},
		{`nothing`},
		{announced, `{"chunk":{"stream":"stdout","data":"aGk="}}`},
		{announced, more, `nothing`},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		first := inputFrame(t, "web", []string{"sleep", "60"}, "")
		first.StreamJson = []byte(messages[0])
		frames := make([]*pb.TerminalFrame, 0, len(messages))
		frames = append(frames, first)
		for _, m := range messages[1:] {
			frames = append(frames, &pb.TerminalFrame{StreamJson: []byte(m)})
		}
		err := (&Server{OnVenue: inVenue(specexec.ShellExecutor{})}).Exec(aStream{&fakeExecStream{ctx: ctx, toRecv: frames}})
		if status.Code(err) != codes.InvalidArgument || ctx.Err() != nil {
			t.Errorf("%q: %v", messages, err)
		}
		cancel()
	}
}
