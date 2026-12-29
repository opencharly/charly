package hostsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type inprocTestServer struct {
	pb.UnimplementedCharlyServer
}

func (inprocTestServer) Copy(stream pb.Charly_CopyServer) error {
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte("copy")})
}

func (inprocTestServer) Console(stream pb.Charly_ConsoleServer) error {
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte("console")})
}

func (inprocTestServer) Resolve(_ context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	return &pb.ResolveOutput{Resolve: append([]byte("resolved:"), in.GetResolve()...)}, nil
}

func (inprocTestServer) Exec(stream pb.Charly_ExecServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"chunk":{"stream":"stdout","data":"aGk="}}`)}); err != nil {
		return err
	}
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
}

func TestInProcClientUnary(t *testing.T) {
	c := NewInProcClient(inprocTestServer{})
	out, err := c.Resolve(context.Background(), &pb.ResolveInput{Resolve: []byte("x")})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if string(out.GetResolve()) != "resolved:x" {
		t.Errorf("reply = %q", out.GetResolve())
	}
}

// TestACopyAndAConsoleReachTheirRow: each one its own, and what the row answers comes back.
func TestACopyAndAConsoleReachTheirRow(t *testing.T) {
	c := NewInProcClient(inprocTestServer{})
	copied, err := c.Copy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	console, err := c.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for want, stream := range map[string]interface {
		Recv() (*pb.TerminalFrame, error)
	}{"copy": copied, "console": console} {
		if f, err := stream.Recv(); err != nil || string(f.GetStreamJson()) != want {
			t.Errorf("%s answers %q, %v", want, f.GetStreamJson(), err)
		}
		if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
			t.Errorf("%s ends with %v", want, err)
		}
	}
}

func TestInProcClientBidiStream(t *testing.T) {
	c := NewInProcClient(inprocTestServer{})
	st, err := c.Exec(context.Background())
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if err := st.Send(&pb.TerminalFrame{InputJson: []byte(`{"identity":"deploy:web"}`)}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = st.CloseSend()
	var frames int
	for {
		f, rerr := st.Recv()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("Recv: %v", rerr)
		}
		if len(f.GetStreamJson()) == 0 {
			t.Error("empty frame received")
		}
		frames++
	}
	if frames != 2 {
		t.Errorf("frames = %d, want 2", frames)
	}
}

// TestAnInProcStreamEndsWithItsMethod: as over a socket, whoever still reads or sends then is let go.
func TestAnInProcStreamEndsWithItsMethod(t *testing.T) {
	left := make(chan error, 1)
	client := startBidiStream(t.Context(), func(stream *bidiStream) error {
		go func() {
			_, err := stream.Recv()
			left <- err
		}()
		return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
	})
	if _, err := client.Recv(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Recv(); !errors.Is(err, io.EOF) {
		t.Errorf("the end of the stream: %v", err)
	}
	if err := <-left; err == nil {
		t.Error("something was received after the end")
	}
	var err error
	for range 100 { // more than the stream holds
		err = client.Send(&pb.TerminalFrame{})
	}
	if !errors.Is(err, io.EOF) {
		t.Errorf("a frame sent after the end: %v", err)
	}
}

// TestTheEndOfWhatAClientSends: the server side of an in-process stream reads it, as over a socket.
func TestTheEndOfWhatAClientSends(t *testing.T) {
	got := make(chan error, 1)
	client := startBidiStream(t.Context(), func(stream *bidiStream) error {
		_, err := stream.Recv()
		got <- err
		return nil
	})
	if err := client.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, io.EOF) {
		t.Errorf("%v, want the end", err)
	}
}

// TestAnErrorOfRunHasACode: one of core's own is `internal` to the caller, as with every row, and a host service without
// the row is `unavailable`.
func TestAnErrorOfRunHasACode(t *testing.T) {
	broken := &Server{OnRun: func(context.Context, string, []byte, []byte, *Terminal) error { return errors.New("broken") }}
	for server, want := range map[*Server]codes.Code{broken: codes.Internal, {}: codes.Unavailable} {
		client, err := NewInProcClient(server).Run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var header spec.CallHeader
		if err := json.Unmarshal([]byte(aHeader), &header); err != nil {
			t.Fatal(err)
		}
		_ = client.Send(&pb.TerminalFrame{HeaderJson: []byte(aHeader), CallId: string(header.CallID), InputJson: []byte(`{}`)}) // the answer says why it could not
		if _, err := client.Recv(); status.Code(err) != want {
			t.Errorf("%v, want the code %s", err, want)
		}
	}
}

// TestAServerWithoutCommandsHasNoneToGet: the request goes on to the state store, as one for every store it lacks.
func TestAServerWithoutCommandsHasNoneToGet(t *testing.T) {
	if _, err := (&Server{}).Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: []byte(aHeader)}); status.Code(err) != codes.Unavailable {
		t.Errorf("%v", err)
	}
}

// TestAPanicOfAMethodGoesOnInItsCaller, as with a method that is no stream.
func TestAPanicOfAMethodGoesOnInItsCaller(t *testing.T) {
	stream, err := NewInProcClient(panickingServer{}).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if why := fmt.Sprint(recover()); !strings.HasPrefix(why, "the plugin\n") || !strings.Contains(why, "panickingServer") {
			t.Errorf("the caller gets %q", why)
		}
	}()
	frame, err := stream.Recv()
	t.Errorf("the caller goes on with %v, %v", frame, err)
}

type panickingServer struct{ pb.UnimplementedCharlyServer }

func (panickingServer) Run(pb.Charly_RunServer) error { panic("the plugin") }
