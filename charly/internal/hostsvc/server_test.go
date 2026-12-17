package hostsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// fakeVenue is a spec.DeployExecutor whose captures and files are fixed test data.
type fakeVenue struct {
	stdout, stderr string
	exit           int
	files          map[string]string
	lastRootScript string
}

func (f *fakeVenue) Venue() string { return "test" }
func (f *fakeVenue) Kind() string  { return "host" }
func (f *fakeVenue) RunSystem(_ context.Context, script string, _ spec.EmitOpts) error {
	f.lastRootScript = script
	// The capture wrapper names its three temp files; fill them as the venue would.
	m := regexp.MustCompile(`> (\S+) 2> (\S+); echo \$\? > (\S+)`).FindStringSubmatch(script)
	if m != nil {
		f.files[m[1]] = "root-stdout"
		f.files[m[2]] = "root-stderr"
		f.files[m[3]] = "7"
	}
	return errors.New("command exited 7")
}
func (f *fakeVenue) RunUser(_ context.Context, script string, _ spec.EmitOpts) error {
	return f.RunSystem(context.Background(), script, spec.EmitOpts{})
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
	b, err := json.Marshal(map[string]any{"identity": identity, "command": command, "run_as": runAs})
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
	v.Register("deploy:web", "kind:pod", &fakeVenue{stdout: "hello\n", stderr: "warn\n", exit: 0})
	s := &Server{Venues: v, ExecAllowed: func(context.Context, string, string, []byte) bool { return true }}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "deploy:web", []string{"sh", "-c", "echo hello"}, "")}}
	if err := s.Exec(st); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	out, errs, exit := arms(t, st.sent)
	if out != "hello\n" || errs != "warn\n" || exit != 0 {
		t.Errorf("frames = stdout %q stderr %q exit %d", out, errs, exit)
	}
}

func TestExecRunsAsRootAndCaptures(t *testing.T) {
	v := NewVenues()
	venue := &fakeVenue{files: map[string]string{}}
	v.Register("deploy:web", "kind:pod", venue)
	s := &Server{Venues: v, ExecAllowed: func(context.Context, string, string, []byte) bool { return true }}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "deploy:web", []string{"sh", "-c", "id"}, "root")}}
	if err := s.Exec(st); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	out, errs, exit := arms(t, st.sent)
	if out != "root-stdout" || errs != "root-stderr" || exit != 7 {
		t.Errorf("root frames = stdout %q stderr %q exit %d", out, errs, exit)
	}
	if !strings.Contains(venue.lastRootScript, "{ id ; }") {
		t.Errorf("the script was not wrapped for root capture: %q", venue.lastRootScript)
	}
}

func TestExecRefusesUnauthorizedVenue(t *testing.T) {
	v := NewVenues()
	v.Register("deploy:web", "kind:pod", &fakeVenue{stdout: "should-not-run\n"})
	s := &Server{Venues: v, ExecAllowed: func(_ context.Context, identity, owner string, _ []byte) bool {
		return identity == "deploy:web" && owner == "kind:vm"
	}}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "deploy:web", []string{"sh", "-c", "echo bad"}, "")}}
	if err := s.Exec(st); err == nil {
		t.Fatal("Exec ran a venue whose owning capability the caller does not serve")
	}
	if len(st.sent) != 0 {
		t.Fatalf("denied Exec sent frames: %v", st.sent)
	}
	if err := (&Server{Venues: v}).Exec(&fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "deploy:web", []string{"sh", "-c", "echo bad"}, "")}}); err == nil {
		t.Fatal("Exec ran a venue with no ExecAllowed policy")
	}
}

func TestExecRefusesUnknownIdentity(t *testing.T) {
	s := &Server{Venues: NewVenues()}
	st := &fakeExecStream{ctx: context.Background(), toRecv: []*pb.TerminalFrame{inputFrame(t, "deploy:none", []string{"sh", "-c", "true"}, "")}}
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
	key, _ := json.Marshal(map[string]any{"state": map[string]any{"identity": "web", "key": "port"}})
	_, gerr := s.Get(context.Background(), &pb.GetInput{Get: key})
	if gerr == nil {
		t.Fatal("get answered without ownership")
	}
}
