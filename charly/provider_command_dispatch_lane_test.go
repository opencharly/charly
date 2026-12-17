package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

// These are the dispatch regressions from charly#1006. Being out of process
// must not alone choose exec: ordinary commands use the connected Run RPC,
// while a declared interactive command keeps the process-replacing path.
type recordingCommandProvider struct {
	pb.UnimplementedCharlyServer
	word    string
	invoked atomic.Int32
	first   atomic.Pointer[pb.TerminalFrame]
}

func (p *recordingCommandProvider) Run(stream pb.Charly_RunServer) error {
	p.invoked.Add(1)
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	p.first.Store(first)
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
}

// Keep a real gRPC boundary so the test observes the same Run method as the
// external placement, not a local Provider stub.
func servedCommandProvider(t *testing.T, prov *recordingCommandProvider) *grpcProvider {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, prov)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	pc := &transport.Conn{Charly: pb.NewCharlyClient(conn)}
	return &grpcProvider{capMeta: capMeta{class: ClassCommand, word: prov.word}, conn: pc}
}

func commandLaneDispatch(word string) externalCommandDispatch {
	field := exportedCommandField(word)
	return externalCommandDispatch{word: word, holder: externalCommandHolder(word, field, nil), field: field}
}

func withConnectedCommand(t *testing.T, rec *recordingCommandProvider, interactive bool) externalCommandDispatch {
	t.Helper()
	gp := servedCommandProvider(t, rec)
	gp.interactive = interactive

	saved := providerRegistry
	r := newRegistry()
	if err := r.register(gp, "test-grpc"); err != nil {
		t.Fatalf("register: %v", err)
	}
	providerRegistry = r
	t.Cleanup(func() { providerRegistry = saved })

	return commandLaneDispatch(rec.word)
}

func TestDispatchCommand_OutOfProcessCommandReachesTheInvokeLane(t *testing.T) {
	rec := &recordingCommandProvider{word: "zzfrontend"}
	d := withConnectedCommand(t, rec, false)

	if err := dispatchCommand(d, ""); err != nil {
		t.Fatalf("dispatchCommand(%s): %v", rec.word, err)
	}
	assertCommandRunFrame(t, rec)
}

// Keep the connected-lane wire independently observable from registration.
// This tests the real dispatch boundary but does not establish that the
// registry can load the command or that a plugin can call back into Charly.
func TestDispatchConnectedCommand_UsesRunRPC(t *testing.T) {
	rec := &recordingCommandProvider{word: "zzfrontend"}
	if err := dispatchConnectedCommand(servedCommandProvider(t, rec), commandLaneDispatch(rec.word), ""); err != nil {
		t.Fatalf("dispatchConnectedCommand(%s): %v", rec.word, err)
	}
	assertCommandRunFrame(t, rec)
}

func assertCommandRunFrame(t *testing.T, rec *recordingCommandProvider) {
	t.Helper()
	if got := rec.invoked.Load(); got != 1 {
		t.Fatalf("out-of-process command called Run %d time(s), want 1 (connected dispatch, not process replacement)", got)
	}
	first := rec.first.Load()
	if first == nil || !json.Valid(first.GetInputJson()) || !json.Valid(first.GetHeaderJson()) {
		t.Fatalf("connected Run did not receive a first frame with JSON input and header: %v", first)
	}
	var hdr callHeader
	if err := json.Unmarshal(first.GetHeaderJson(), &hdr); err != nil {
		t.Fatalf("decode Run header: %v", err)
	}
	if hdr.CallID == "" || hdr.Key != providerKey(ClassCommand, rec.word, "") {
		t.Fatalf("Run header addressed %q with call ID %q, want %q and a nonempty call ID", hdr.Key, hdr.CallID, providerKey(ClassCommand, rec.word, ""))
	}
}

func TestDispatchCommand_InteractiveCommandKeepsTheExecLane(t *testing.T) {
	rec := &recordingCommandProvider{word: "zzstdio"}
	d := withConnectedCommand(t, rec, true)

	// A resolved-but-missing executable makes the actual exec return without
	// replacing the tests. A generic pre-exec error would not prove the lane.
	missing := filepath.Join(t.TempDir(), "missing-command")
	saved := bakedPluginBinaries
	bakedPluginBinaries = map[string]string{providerKey(ClassCommand, rec.word, ""): missing}
	t.Cleanup(func() { bakedPluginBinaries = saved })
	err := dispatchCommand(d, "")
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "exec "+missing) {
		t.Fatalf("interactive dispatch: %v, want exec of %s to report not found", err, missing)
	}

	if got := rec.invoked.Load(); got != 0 {
		t.Fatalf("interactive command called Run %d time(s); it must keep process-replacing exec for terminal inheritance", got)
	}
}
