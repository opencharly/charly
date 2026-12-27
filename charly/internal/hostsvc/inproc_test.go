package hostsvc

import (
	"context"
	"errors"
	"io"
	"testing"

	pb "github.com/opencharly/spec/proto"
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
