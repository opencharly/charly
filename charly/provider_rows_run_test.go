package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc"
)

// fakeRunClient is a Charly client whose `run` bidi stream sends two stdout chunks and an exit
// frame, recording the first frame core sent.
type fakeRunClient struct {
	pb.CharlyClient
	sent *pb.TerminalFrame
}

func (f *fakeRunClient) Run(_ context.Context, _ ...grpc.CallOption) (pb.Charly_RunClient, error) {
	return &fakeRunStream{f: f}, nil
}

type fakeRunStream struct {
	grpc.ClientStream
	f      *fakeRunClient
	frames []*pb.TerminalFrame
}

func (s *fakeRunStream) Send(frame *pb.TerminalFrame) error {
	if s.f.sent == nil {
		s.f.sent = frame
	}
	if len(s.frames) == 0 {
		for _, chunk := range []string{"hello ", "world\n"} {
			arm, _ := json.Marshal(map[string]any{"chunk": map[string]any{
				"stream": "stdout", "data": base64.StdEncoding.EncodeToString([]byte(chunk)),
			}})
			s.frames = append(s.frames, &pb.TerminalFrame{StreamJson: arm})
		}
		exit, _ := json.Marshal(map[string]any{"exit": map[string]any{"exit_status": 0}})
		s.frames = append(s.frames, &pb.TerminalFrame{StreamJson: exit})
	}
	return nil
}

func (s *fakeRunStream) Recv() (*pb.TerminalFrame, error) {
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	f := s.frames[0]
	s.frames = s.frames[1:]
	return f, nil
}

// TestRunTerminalRowStreamsStdoutAndExit pins the `run` row transport: the first client frame
// carries the #RunInput payload (and the call header), stdout chunk frames are written to this
// process's stdout, and an exit-0 frame ends the call without error.
func TestRunTerminalRowStreamsStdoutAndExit(t *testing.T) {
	client := &fakeRunClient{}
	payload := []byte(`{"config":{"args":["--json"]}}`)
	hdr, _ := jsonHeader("subcommand:check")

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	_, runErr := runTerminalRow(context.Background(), client, "subcommand:check", hdr, payload)
	_ = w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	_ = r.Close()
	if runErr != nil {
		t.Fatalf("runTerminalRow: %v", runErr)
	}
	if string(out) != "hello world\n" {
		t.Fatalf("stdout = %q, want the two chunk frames", out)
	}
	if client.sent == nil || string(client.sent.GetInputJson()) != string(payload) {
		t.Fatalf("first client frame input = %q, want the #RunInput payload", client.sent.GetInputJson())
	}
	if !strings.Contains(string(client.sent.GetHeaderJson()), "subcommand:check") {
		t.Fatalf("first client frame header = %s, want the call header", client.sent.GetHeaderJson())
	}
}

func jsonHeader(key string) ([]byte, error) {
	return json.Marshal(callHeader{CallID: "c1", Key: key})
}
