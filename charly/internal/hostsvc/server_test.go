package hostsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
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
func (f *fakeVenue) RunCapture(context.Context, string) (string, string, int, error) {
	return f.stdout, f.stderr, f.exit, f.err
}
func (f *fakeVenue) RunWith(ctx context.Context, _ string, stdio spec.Stdio) (int, error) {
	if f.waits {
		<-ctx.Done()
		return -1, ctx.Err()
	}
	for _, said := range []struct {
		text string
		to   io.Writer
	}{{f.stdout, stdio.Out}, {f.stderr, stdio.Err}} {
		if said.text == "" {
			continue
		}
		if _, err := io.WriteString(said.to, said.text); err != nil {
			return -1, err
		}
	}
	return f.exit, f.err
}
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
	b, err := json.Marshal(spec.ExecInput{Identity: spec.Ref(identity), Command: arguments, Run_as: spec.Account(runAs)})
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

// inVenue lets every caller into ex, for a call that goes on.
func inVenue(ex spec.DeployExecutor) func(context.Context, string, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
	return func(context.Context, string, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
		return context.Background(), ex, nil
	}
}

func TestExecStreamsOutputAndExit(t *testing.T) {
	s := &Server{OnVenue: inVenue(&fakeVenue{stdout: "hello\n", stderr: "warn\n", exit: 0})}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo hello"}, "")}}
	if err := s.Exec(st); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	out, errs, exit := arms(t, st.sent)
	if out != "hello\n" || errs != "warn\n" || exit != 0 {
		t.Errorf("frames = stdout %q stderr %q exit %d", out, errs, exit)
	}
}

func TestExecRunsInNoVenueItIsNotGiven(t *testing.T) {
	s := &Server{OnVenue: func(_ context.Context, _ string, identity spec.Ref, _ []byte) (context.Context, spec.DeployExecutor, error) {
		return nil, nil, callerror.Errorf("not_found", "no command in %s", identity)
	}}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo bad"}, "")}}
	if err := s.Exec(st); status.Code(err) != codes.NotFound {
		t.Fatalf("Exec in a venue that is not there: %v", err)
	}
	if len(st.sent) != 0 {
		t.Fatalf("refused Exec sent frames: %v", st.sent)
	}
	if err := (&Server{}).Exec(&fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo bad"}, "")}}); status.Code(err) != codes.Unavailable {
		t.Fatalf("Exec of a host that gives no venue: %v", err)
	}
}

// TestAStateRowIsJudgedByItsDeployment (D-ROLE-7): the host learns which deployment's state a request is about, and none
// of a request about something else. What it refuses reaches no store.
func TestAStateRowIsJudgedByItsDeployment(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	store, err := statestore.OpenDefault()
	if err != nil {
		t.Fatal(err)
	}
	var row string
	var about spec.Ref
	scope, refusal := &statestore.Scope{RecordPlugin: "asker", OwnsKind: func(spec.Ref) bool { return false }}, error(nil)
	s := &Server{
		Store: func() (*statestore.Store, error) { return store, nil },
		ScopeFor: func(_ context.Context, asked string, identity spec.Ref, _ []byte) (*statestore.Scope, error) {
			row, about = asked, identity
			return scope, refusal
		},
	}
	header := []byte(aHeader)
	get := func(request string) error {
		_, err := s.Get(t.Context(), &pb.GetInput{Get: []byte(request), HeaderJson: header})
		return err
	}
	put := func(request string) error {
		_, err := s.Put(t.Context(), &pb.PutInput{Put: []byte(request), HeaderJson: header})
		return err
	}
	rows := map[string]struct {
		row   string
		about spec.Ref
		ask   func() error
		code  codes.Code
	}{
		"get state":                        {"get", "web", func() error { return get(`{"state":{"identity":"web","name":"port"}}`) }, codes.InvalidArgument},
		"put state":                        {"put", "web", func() error { return put(`{"state":{},"key":{"identity":"web","name":"port"}}`) }, codes.InvalidArgument},
		"get record":                       {"get", "", func() error { return get(`{"record":"port"}`) }, codes.NotFound},
		"get config of a host without one": {"get", "", func() error { return get(`{"config":{}}`) }, codes.OK},
		"put record":                       {"put", "", func() error { return put(`{"record":{},"key":"last"}`) }, codes.OK},
		"list": {"list", "", func() error {
			_, err := s.List(t.Context(), &pb.ListInput{List: []byte(`{"store":"record"}`), HeaderJson: header})
			return err
		}, codes.OK},
		"delete": {"delete", "", func() error {
			_, err := s.Delete(t.Context(), &pb.DeleteInput{Delete: []byte(`{"record":"never"}`), HeaderJson: header})
			return err
		}, codes.NotFound},
		"commit": {"commit", "web", func() error {
			_, err := s.Commit(t.Context(), &pb.CommitInput{Commit: []byte(`{"identity":"web","revision":"sha256:0000000000000000000000000000000000000000000000000000000000000000","record":[]}`), HeaderJson: header})
			return err
		}, codes.InvalidArgument},
	}
	for name, c := range rows {
		if err := c.ask(); status.Code(err) != c.code || row != c.row || about != c.about {
			t.Errorf("%s: %v, as %s about %q; want %s, as %s about %q", name, err, row, about, c.code, c.row, c.about)
		}
	}
	refusal = callerror.Errorf("not_found", "no node of the call")
	for name, c := range rows {
		if err := c.ask(); status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "no node of the call") {
			t.Errorf("%s, which the host refuses: %v", name, err)
		}
	}
	s.ScopeFor = nil
	for name, c := range rows {
		if err := c.ask(); status.Code(err) != codes.Unavailable {
			t.Errorf("%s of a host without a scope: %v", name, err)
		}
	}
}

// execIn runs one command in the venue ex, with the frames after the request.
func execIn(t *testing.T, ctx context.Context, ex spec.DeployExecutor, more ...*pb.TerminalFrame) (*fakeExecStream, error) {
	t.Helper()
	s := &Server{OnVenue: inVenue(ex)}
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
	call, end := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer end()
	s := &Server{OnVenue: func(context.Context, string, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
		return call, &fakeVenue{waits: true}, nil
	}}
	stream, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err := s.Exec(&fakeExecStream{ctx: stream, toRecv: []*pb.TerminalFrame{inputFrame(t, "", []string{"true"}, "")}})
	if status.Code(err) != codes.DeadlineExceeded || stream.Err() != nil {
		t.Errorf("%v, the stream %v", err, stream.Err())
	}
}

// TestAStoreThatDoesNotOpenSaysWhy.
func TestAStoreThatDoesNotOpenSaysWhy(t *testing.T) {
	s := &Server{
		ScopeFor: func(context.Context, string, spec.Ref, []byte) (*statestore.Scope, error) {
			return &statestore.Scope{}, nil
		},
		Store: func() (*statestore.Store, error) { return nil, errors.New("read-only file system") },
	}
	_, err := s.Get(t.Context(), &pb.GetInput{Get: []byte(`{"state":{"identity":"web","name":"port"}}`), HeaderJson: []byte(aHeader)})
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "read-only file system") {
		t.Errorf("%v", err)
	}
}
