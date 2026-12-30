package hostsvc

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// notHere is the shell of this machine as a venue of somewhere else.
type notHere struct{ specexec.ShellExecutor }

// TestAnAddressLastsAsLongAsTheCall (D-VENUE-5): it outlives the answer that gives it, and ends with the call.
func TestAnAddressLastsAsLongAsTheCall(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, "hello")
			_ = conn.Close()
		}
	}()
	port := spec.Port(netip.MustParseAddrPort(listener.Addr().String()).Port())
	for name, executor := range map[string]func(*Server) *specexec.Executor{
		"over a socket": func(s *Server) *specexec.Executor { return specexec.NewInProcExecutor(overASocket(t, s), "web") },
		"built in":      func(s *Server) *specexec.Executor { return specexec.NewInProcExecutor(NewInProcClient(s), "web") },
	} {
		call, end := context.WithCancel(t.Context())
		defer end()
		server := &Server{OnVenue: func(_ context.Context, row string, identity spec.Ref, _ []byte) (context.Context, spec.DeployExecutor, error) {
			if row != "forward" || identity != "web" {
				t.Errorf("%s: asked for %s in %q", name, row, identity)
			}
			return call, notHere{}, nil
		}}
		address, err := executor(server).Forward(aCall(t), "", port)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		conn, err := net.Dial("tcp", string(address))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := io.ReadAll(conn); string(got) != "hello" || err != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		_ = conn.Close()
		end()
		for open(address) { // it closes at once, or the limit of the run ends the test
			time.Sleep(time.Millisecond)
		}
	}
}

func open(address spec.Address) bool {
	conn, err := net.Dial("tcp", string(address))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// hangingVenue runs a command until its context ends.
type hangingVenue struct {
	fakeVenue
	began, ended chan struct{}
}

func (v *hangingVenue) RunCapture(ctx context.Context, _ string) (string, string, int, error) {
	close(v.began)
	<-ctx.Done()
	close(v.ended)
	return "", "", -1, errors.New("cut")
}

// TestWhatEndsAForward (D-PROTO-8): the venue is asked no longer than the request and its call go on.
func TestWhatEndsAForward(t *testing.T) {
	for name, client := range map[string]func(*Server) pb.CharlyClient{
		"over a socket": func(s *Server) pb.CharlyClient { return overASocket(t, s) },
		"built in":      func(s *Server) pb.CharlyClient { return NewInProcClient(s) },
	} {
		for _, ends := range []string{"the request", "the call"} {
			request, endRequest := context.WithCancel(aCall(t))
			defer endRequest()
			call, endCall := context.WithCancel(t.Context())
			defer endCall()
			venue := &hangingVenue{began: make(chan struct{}), ended: make(chan struct{})}
			server := &Server{OnVenue: func(context.Context, string, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
				return call, venue, nil
			}}
			go func() {
				<-venue.began
				if ends == "the call" {
					endCall()
				} else {
					endRequest()
				}
			}()
			if _, err := specexec.NewInProcExecutor(client(server), "web").Forward(request, "", 80); err == nil || !strings.Contains(err.Error(), "canceled") {
				t.Errorf("%s, %s ends: %v", name, ends, err)
			}
			<-venue.ended // or the limit of the run ends the test
		}
	}
}

// TestAPortIsOnTheLoopbackOfTheVenue where the request names no host, as `#ForwardInput` has it.
func TestAPortIsOnTheLoopbackOfTheVenue(t *testing.T) {
	out, err := (&Server{OnVenue: inVenue(specexec.ShellExecutor{})}).Forward(t.Context(), &pb.ForwardInput{Forward: []byte(`{"identity":"web","port":80}`), HeaderJson: []byte(aHeader)})
	if got := string(out.GetForward()); err != nil || got != `{"address":"127.0.0.1:80"}` {
		t.Errorf("%s, %v", got, err)
	}
}

// TestForwardSaysWhyThereIsNoAddress: an answer of core as it is, and a venue that cannot give one.
func TestForwardSaysWhyThereIsNoAddress(t *testing.T) {
	gone := func(context.Context, string, spec.Ref, []byte) (context.Context, spec.DeployExecutor, error) {
		return nil, nil, callerror.Errorf("not_found", "no such one")
	}
	for name, c := range map[string]struct {
		server *Server
		code   codes.Code
		says   string
	}{
		"the host has none":      {&Server{}, codes.Unavailable, "forward: the host has no venue"},
		"there is no such venue": {&Server{OnVenue: gone}, codes.NotFound, "no such one"},
		"the venue has no way":   {&Server{OnVenue: inVenue(&fakeVenue{stderr: "neither", exit: 1})}, codes.Unavailable, `port 80 of the venue "web": no program of the venue opens a connection: neither`},
		"the port is not there":  {&Server{OnVenue: inVenue(&fakeVenue{})}, codes.InvalidArgument, "port"},
	} {
		request := `{"identity":"web","port":80}`
		if c.code == codes.InvalidArgument {
			request = `{"identity":"web"}`
		}
		out, err := c.server.Forward(t.Context(), &pb.ForwardInput{Forward: []byte(request), HeaderJson: []byte(aHeader)})
		if status.Code(err) != c.code || !strings.Contains(err.Error(), c.says) || out != nil {
			t.Errorf("%s: %v, %v", name, out, err)
		}
	}
}

// TestCoreServesEveryRowOfTheHost (D-PROTO-13): the transport has the rows of a plugin too, of which `describe` and
// `shutdown` are the plugin's alone. A row without a method answers every plugin that it is not implemented.
func TestCoreServesEveryRowOfTheHost(t *testing.T) {
	rows, missing := make([]string, 0, len(pb.Charly_ServiceDesc.Methods)+len(pb.Charly_ServiceDesc.Streams)), []string{}
	for _, m := range pb.Charly_ServiceDesc.Methods {
		rows = append(rows, m.MethodName)
	}
	for _, s := range pb.Charly_ServiceDesc.Streams {
		rows = append(rows, s.StreamName)
	}
	server := reflect.TypeFor[*Server]()
	for _, row := range rows {
		method, ok := server.MethodByName(strings.ToUpper(row[:1]) + row[1:])
		if !ok {
			t.Fatalf("the transport has no method for the row %s", row)
		}
		f := runtime.FuncForPC(method.Func.Pointer())
		if file, _ := f.FileLine(f.Entry()); file == "<autogenerated>" { // the one of pb.UnimplementedCharlyServer
			missing = append(missing, row)
		}
	}
	if slices.Sort(missing); !slices.Equal(missing, []string{"describe", "shutdown"}) {
		t.Errorf("core serves no row of %v", missing)
	}
}
