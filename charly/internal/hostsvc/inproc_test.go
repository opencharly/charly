package hostsvc

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type inprocTestServer struct {
	pb.UnimplementedCharlyServer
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
	client, err := NewInProcClient(&Server{OnRun: func(stream pb.Charly_RunServer) error {
		go func() {
			_, err := stream.Recv()
			left <- err
		}()
		return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
	}}).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Recv(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Recv(); !errors.Is(err, io.EOF) {
		t.Errorf("the end of the stream: %v", err)
	}
	if err := <-left; err == nil {
		t.Error("something was received after the end")
	}
	for range 100 { // more than the stream holds
		err = client.Send(&pb.TerminalFrame{})
	}
	if !errors.Is(err, io.EOF) {
		t.Errorf("a frame sent after the end: %v", err)
	}
}

// TestAnErrorOfRunHasACode: one of core's own is `internal` to the caller, as with every row.
func TestAnErrorOfRunHasACode(t *testing.T) {
	client, err := NewInProcClient(&Server{OnRun: func(pb.Charly_RunServer) error { return errors.New("broken") }}).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Recv(); status.Code(err) != codes.Internal || !strings.Contains(err.Error(), "broken") {
		t.Errorf("%v, want the code internal", err)
	}
}

// TestTheEndOfWhatAClientSends: the server side of an in-process stream reads it, as over a socket.
func TestTheEndOfWhatAClientSends(t *testing.T) {
	got := make(chan error, 1)
	client, err := NewInProcClient(&Server{OnRun: func(stream pb.Charly_RunServer) error {
		_, err := stream.Recv()
		got <- err
		return nil
	}}).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, io.EOF) {
		t.Errorf("%v, want the end", err)
	}
}

// TestAServerWithoutRunHasNoSuchRow: it says so, as of every method it lacks.
func TestAServerWithoutRunHasNoSuchRow(t *testing.T) {
	client, err := NewInProcClient(&Server{}).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Recv(); status.Code(err) != codes.Unimplemented {
		t.Errorf("%v", err)
	}
}

// TestAServerWithoutCommandsHasNoneToGet: the request goes on to the state store, as one for every store it lacks.
func TestAServerWithoutCommandsHasNoneToGet(t *testing.T) {
	if _, err := (&Server{}).Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: []byte(aHeader)}); status.Code(err) != codes.Unavailable {
		t.Errorf("%v", err)
	}
}
