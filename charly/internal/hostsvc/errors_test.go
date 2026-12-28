package hostsvc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// anEvent is a report of a plugin.
const anEvent = `{"call_id":"00000000000000000000000000000000","activity":"build","message":"begun"}`

// overWire is a client of s behind a real gRPC connection.
func overWire(t *testing.T, s *Server) pb.CharlyClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterCharlyServer(server, s)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///hostsvc", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewCharlyClient(conn)
}

// TestACallFailsWithItsError: over the wire and in the process alike, a call that fails ends with the status of its
// code and the whole #Error, however many callers pass it on (D-PROTO-3, D-PROTO-7).
func TestACallFailsWithItsError(t *testing.T) {
	whole := &callerror.Error{Said: spec.Error{
		Code: "conflict", Message: "two owners", Identity: "web.db", Position: &spec.Position{File: "charly.yml", Line: 7},
		Diagnostic: []spec.Diagnostic{{Severity: "error", Message: "is no user"}},
	}}
	for name, c := range map[string]struct {
		fail error
		code codes.Code
		want spec.Error
	}{
		"an #Error":        {whole, codes.Aborted, whole.Said},
		"one passed on":    {fmt.Errorf("resolve kind:pod of plugin p: %w", callerror.Received(whole, nil)), codes.Aborted, whole.Said},
		"a refusal":        {callerror.Errorf("invalid", "no"), codes.InvalidArgument, spec.Error{Code: "invalid", Message: "no"}},
		"a status alone":   {status.Error(codes.NotFound, "no digest"), codes.NotFound, spec.Error{Code: "not_found", Message: "no digest"}},
		"any other error":  {errors.New("disk full"), codes.Internal, spec.Error{Code: "internal", Message: "disk full"}},
		"a cancelled call": {context.Canceled, codes.Canceled, spec.Error{Code: "cancelled", Message: "context canceled"}},
	} {
		s := &Server{
			OnReport: func(context.Context, []byte, []byte) error { return c.fail },
			Relay:    func(context.Context, string, string, []byte, []byte) ([]byte, error) { return nil, c.fail },
		}
		for at, client := range map[string]pb.CharlyClient{"wire": overWire(t, s), "process": NewInProcClient(s)} {
			_, own := client.Report(t.Context(), &pb.ReportInput{Report: []byte(anEvent), HeaderJson: []byte(aHeader)})
			_, relayed := client.Resolve(t.Context(), &pb.ResolveInput{HeaderJson: []byte(aHeader)})
			for row, err := range map[string]error{"report": own, "resolve": relayed} {
				var got *callerror.Error
				if status.Code(err) != c.code || !errors.As(callerror.Received(err, nil), &got) || !reflect.DeepEqual(got.Said, c.want) {
					t.Errorf("%s, %s in the %s: status %s, %+v; want %s, %+v", name, row, at, status.Code(err), got, c.code, c.want)
				}
			}
		}
	}
}
