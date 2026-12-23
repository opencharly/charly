package hostsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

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
	return f.stdout, f.stderr, f.exit, nil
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
	return &pb.TerminalFrame{InputJson: b}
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

func TestExecRunsAsDeploymentUser(t *testing.T) {
	v := NewVenues()
	v.Register("web", "kind:pod", &fakeVenue{stdout: "hello\n", stderr: "warn\n", exit: 0})
	s := &Server{Venues: v, ExecAllowed: func(context.Context, string, string, []byte) bool { return true }}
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
	v.Register("web", "kind:pod", &fakeVenue{stdout: "should-not-run\n"})
	s := &Server{Venues: v, ExecAllowed: func(_ context.Context, identity, owner string, _ []byte) bool {
		return identity == "web" && owner == "kind:vm"
	}}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo bad"}, "")}}
	if err := s.Exec(st); err == nil {
		t.Fatal("Exec ran a venue whose owning capability the caller does not serve")
	}
	if len(st.sent) != 0 {
		t.Fatalf("denied Exec sent frames: %v", st.sent)
	}
	if err := (&Server{Venues: v}).Exec(&fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "web", []string{"sh", "-c", "echo bad"}, "")}}); err == nil {
		t.Fatal("Exec ran a venue with no ExecAllowed policy")
	}
}

func TestExecRefusesUnknownIdentity(t *testing.T) {
	s := &Server{Venues: NewVenues()}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "none", []string{"sh", "-c", "true"}, "")}}
	if err := s.Exec(st); err == nil {
		t.Fatal("Exec answered an identity with no registered venue")
	}
}

func TestGetDeniesWithoutOwnership(t *testing.T) {
	store, err := statestore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Store: store,
		ScopeFor: func(context.Context, []byte) *statestore.Scope {
			return &statestore.Scope{OwnsKind: func(spec.Ref) bool { return false }}
		},
	}
	key, _ := json.Marshal(map[string]any{"state": map[string]any{"identity": "web", "name": "port"}})
	_, gerr := s.Get(context.Background(), &pb.GetInput{Get: key})
	if status.Code(gerr) != codes.PermissionDenied {
		t.Fatalf("get without ownership: %v", gerr)
	}
}
