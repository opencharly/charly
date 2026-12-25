package hostsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeVenue is a spec.DeployExecutor whose captures and files are fixed test data.
type fakeVenue struct {
	stdout, stderr string
	exit           int
	err            error
	waits          bool // a command runs until its call ends
	files          map[string]string
}

func (f *fakeVenue) Venue() string { return "test" }
func (f *fakeVenue) Kind() string  { return "host" }
func (f *fakeVenue) RunSystem(context.Context, string, spec.EmitOpts) error {
	return errors.New("not used")
}
func (f *fakeVenue) RunUser(context.Context, string, spec.EmitOpts) error {
	return errors.New("not used")
}
func (f *fakeVenue) RunBuilder(context.Context, spec.BuilderRunOpts) ([]byte, error) {
	return nil, errors.New("not used")
}
func (f *fakeVenue) PutFile(context.Context, string, string, uint32, bool, spec.EmitOpts) error {
	return nil
}
func (f *fakeVenue) GetFile(_ context.Context, remotePath string, _ bool, _ spec.EmitOpts) ([]byte, error) {
	v, ok := f.files[remotePath]
	if !ok {
		return nil, errors.New("no such file")
	}
	return []byte(v), nil
}
func (f *fakeVenue) RunCapture(ctx context.Context, _ string) (string, string, int, error) {
	if f.waits {
		<-ctx.Done()
		return "", "", 0, ctx.Err()
	}
	return f.stdout, f.stderr, f.exit, f.err
}
func (f *fakeVenue) RunInteractive(context.Context, string) (int, error) { return 0, nil }
func (f *fakeVenue) RunStream(context.Context, string) (int, error)      { return 0, nil }
func (f *fakeVenue) ResolveHome(_ context.Context, _ string) (string, error) {
	return "/home/test", nil
}

// fakeExecStream is the server side of the bidi Exec call.
type fakeExecStream struct {
	pb.Charly_ExecServer
	ctx    context.Context
	toRecv []*pb.TerminalFrame
	sent   []*pb.TerminalFrame
}

func (s *fakeExecStream) Context() context.Context       { return s.ctx }
func (s *fakeExecStream) Send(f *pb.TerminalFrame) error { s.sent = append(s.sent, f); return nil }
func (s *fakeExecStream) Recv() (*pb.TerminalFrame, error) {
	if len(s.toRecv) == 0 {
		return nil, context.Canceled
	}
	f := s.toRecv[0]
	s.toRecv = s.toRecv[1:]
	return f, nil
}

// streamArm is one arm of what `exec` streams.
type streamArm struct {
	Chunk *struct {
		Stream string `json:"stream"`
		Data   string `json:"data"`
	} `json:"chunk"`
	Exit *struct {
		ExitStatus int `json:"exit_status"`
	} `json:"exit"`
}

// aHeader is the header of a call.
const aHeader = `{"call_id":"0123456789abcdef0123456789abcdef","key":"kind:pod","project":"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","deadline":"60s","grace":"10s"}`

func inputFrame(t *testing.T, identity string, command []string, runAs string) *pb.TerminalFrame {
	t.Helper()
	arguments := make([]spec.Text, len(command))
	for i, arg := range command {
		arguments[i] = spec.Text(arg)
	}
	b, err := json.Marshal(spec.ExecInput{Identity: spec.Ref(identity), Command: arguments, Run_as: spec.Name(runAs)})
	if err != nil {
		t.Fatal(err)
	}
	return &pb.TerminalFrame{InputJson: b, HeaderJson: []byte(aHeader)}
}

func arms(t *testing.T, frames []*pb.TerminalFrame) (stdout, stderr string, exit int) {
	t.Helper()
	for _, f := range frames {
		var a streamArm
		if err := json.Unmarshal(f.GetStreamJson(), &a); err != nil {
			t.Fatalf("decode frame: %v", err)
		}
		if a.Chunk != nil {
			data, _ := base64.StdEncoding.DecodeString(a.Chunk.Data)
			if a.Chunk.Stream == "stdout" {
				stdout += string(data)
			} else {
				stderr += string(data)
			}
		}
		if a.Exit != nil {
			exit = a.Exit.ExitStatus
		}
	}
	return
}

// anyCall lets every caller exec, for a call that goes on.
func anyCall(_ context.Context, identity spec.Ref, _ []byte) (context.Context, spec.Ref, error) {
	return context.Background(), identity, nil
}

func TestExecStreamsOutputAndExit(t *testing.T) {
	v := NewVenues()
	v.Register("web", &fakeVenue{stdout: "hello\n", stderr: "warn\n", exit: 0})
	s := &Server{Venues: v, ExecCall: anyCall}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo hello"}, "")}}
	if err := s.Exec(st); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	out, errs, exit := arms(t, st.sent)
	if out != "hello\n" || errs != "warn\n" || exit != 0 {
		t.Errorf("frames = stdout %q stderr %q exit %d", out, errs, exit)
	}
}

func TestExecRefusesUnauthorizedVenue(t *testing.T) {
	v := NewVenues()
	v.Register("web", &fakeVenue{stdout: "should-not-run\n"})
	s := &Server{Venues: v, ExecCall: func(ctx context.Context, identity spec.Ref, _ []byte) (context.Context, spec.Ref, error) {
		return ctx, identity, callerror.Errorf("denied", "no command in %s", identity)
	}}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo bad"}, "")}}
	if err := s.Exec(st); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Exec in a venue the caller may not use: %v", err)
	}
	if len(st.sent) != 0 {
		t.Fatalf("denied Exec sent frames: %v", st.sent)
	}
	if err := (&Server{Venues: v}).Exec(&fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo bad"}, "")}}); err == nil {
		t.Fatal("Exec ran a venue with no ExecCall policy")
	}
}

func TestExecRefusesUnknownIdentity(t *testing.T) {
	s := &Server{Venues: NewVenues(), ExecCall: anyCall}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "none", []string{"sh", "-c", "true"}, "")}}
	if err := s.Exec(st); status.Code(err) != codes.NotFound {
		t.Fatalf("an identity with no registered venue: %v", err)
	}
}

func TestGetDeniesWithoutOwnership(t *testing.T) {
	store, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Store: func() (*statestore.Store, error) { return store, nil },
		ScopeFor: func(context.Context, string, []byte) *statestore.Scope {
			return &statestore.Scope{OwnsKind: func(spec.Ref) bool { return false }}
		},
	}
	key, _ := json.Marshal(map[string]any{"state": map[string]any{"identity": "web", "name": "port"}})
	_, gerr := s.Get(context.Background(), &pb.GetInput{Get: key, HeaderJson: []byte(aHeader)})
	if status.Code(gerr) != codes.PermissionDenied {
		t.Fatalf("get without ownership: %v", gerr)
	}
}

// execIn runs one command in the venue ex, with the frames after the request.
func execIn(t *testing.T, ctx context.Context, ex spec.DeployExecutor, more ...*pb.TerminalFrame) (*fakeExecStream, error) {
	t.Helper()
	v := NewVenues()
	v.Register("web", ex)
	s := &Server{Venues: v, ExecCall: anyCall}
	st := &fakeExecStream{ctx: ctx, toRecv: append([]*pb.TerminalFrame{inputFrame(t, "web", []string{"true"}, "")}, more...)}
	return st, s.Exec(st)
}

// TestACommandThatDidNotRunIsAnError: it has no exit status, so the caller gets the cause.
func TestACommandThatDidNotRunIsAnError(t *testing.T) {
	st, err := execIn(t, t.Context(), &fakeVenue{err: errors.New("no route to host")})
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "no route to host") {
		t.Errorf("%v", err)
	}
	if len(st.sent) != 0 {
		t.Errorf("frames %v", st.sent)
	}
}

// TestACommandEndsWithTheCallItRunsFor (D-PROTO-8), also when the stream goes on.
func TestACommandEndsWithTheCallItRunsFor(t *testing.T) {
	v := NewVenues()
	v.Register("web", &fakeVenue{waits: true})
	call, end := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer end()
	s := &Server{Venues: v, ExecCall: func(context.Context, spec.Ref, []byte) (context.Context, spec.Ref, error) { return call, "web", nil }}
	stream, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err := s.Exec(&fakeExecStream{ctx: stream, toRecv: []*pb.TerminalFrame{inputFrame(t, "", []string{"true"}, "")}})
	if status.Code(err) != codes.DeadlineExceeded || stream.Err() != nil {
		t.Errorf("%v, the stream %v", err, stream.Err())
	}
}

// TestInputForACommandIsRefused: the executor of a venue has no way to give it to the command.
func TestInputForACommandIsRefused(t *testing.T) {
	for _, frame := range []string{`{"chunk":{"stream":"stdin","data":"aGk="}}`, `{"resize":{"height":1,"width":1}}`, `nothing`} {
		bounded, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		if _, err := execIn(t, bounded, &fakeVenue{waits: true}, &pb.TerminalFrame{StreamJson: []byte(frame)}); status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "takes no input") {
			t.Errorf("%s: %v", frame, err)
		}
		cancel()
	}
}

// TestAReleaseEndsItsOwnBinding: whichever of two bindings of one identity ends first, the other one stays. The
// newest is the one that is used.
func TestAReleaseEndsItsOwnBinding(t *testing.T) {
	for _, endFirst := range []int{0, 1} {
		v := NewVenues()
		venue := []*fakeVenue{{stdout: "0"}, {stdout: "1"}}
		release := []func(){v.Register("web", venue[0]), v.Register("web", venue[1])}
		if got, err := v.Resolve("web"); got != venue[1] || err != nil {
			t.Errorf("of both: %v, %v", got, err)
		}
		release[endFirst]()
		if got, err := v.Resolve("web"); got != venue[1-endFirst] || err != nil {
			t.Errorf("without %d: %v, %v", endFirst, got, err)
		}
		release[1-endFirst]()
		if _, err := v.Resolve("web"); err == nil {
			t.Error("a released binding is still there")
		}
	}
}

// TestAStoreThatDoesNotOpenSaysWhy.
func TestAStoreThatDoesNotOpenSaysWhy(t *testing.T) {
	s := &Server{Store: func() (*statestore.Store, error) { return nil, errors.New("read-only file system") }}
	_, err := s.Get(t.Context(), &pb.GetInput{Get: []byte(`{"state":{"identity":"web","name":"port"}}`), HeaderJson: []byte(aHeader)})
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "read-only file system") {
		t.Errorf("%v", err)
	}
}
