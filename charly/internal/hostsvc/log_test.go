package hostsvc

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// framesOf reads a `log` stream to its end: each frame's arm and its output, as the wire carries them.
func framesOf(t *testing.T, client pb.CharlyClient, in *pb.LogInput) (arms []string, reply string, err error) {
	t.Helper()
	stream, err := client.Log(t.Context(), in)
	if err != nil {
		return nil, "", err
	}
	for {
		frame, rerr := stream.Recv()
		if errors.Is(rerr, io.EOF) {
			return arms, reply, nil
		}
		if rerr != nil {
			return arms, reply, rerr
		}
		if arm := frame.GetStreamJson(); len(arm) > 0 {
			arms = append(arms, string(arm))
		}
		if out := frame.GetReplyJson(); len(out) > 0 {
			reply = string(out)
		}
	}
}

// TestLogRelaysTheStreamAndEndsWithItsOutput (D-PROTO-1, D-PROTO-10): the handler hands the key, the #LogRequest and
// the call header to core, sends each arm in a frame of its own and the row's output in the last frame, alone.
func TestLogRelaysTheStreamAndEndsWithItsOutput(t *testing.T) {
	header := aHeader
	var got []string
	client := NewInProcClient(&Server{OnLog: func(_ context.Context, key string, payload, headerJSON []byte, send func([]byte) error) ([]byte, error) {
		got = append(got, key, string(payload), string(headerJSON))
		if err := send([]byte(`{"chunk":{"stream":"stdout","data":"aGk="}}`)); err != nil {
			return nil, err
		}
		return []byte(`{}`), nil
	}})
	arms, reply, err := framesOf(t, client, &pb.LogInput{Log: []byte(`{"identity":"web","follow":true}`), HeaderJson: []byte(header)})
	if err != nil || reply != `{}` || len(arms) != 1 || arms[0] != `{"chunk":{"stream":"stdout","data":"aGk="}}` {
		t.Fatalf("arms %q, output %q, %v", arms, reply, err)
	}
	if len(got) != 3 || got[0] != "kind:pod" || got[1] != `{"identity":"web","follow":true}` || got[2] != header {
		t.Errorf("core was handed %q", got)
	}
}

// TestLogRefusesWhatIsNoRequest (D-PROTO-6): a header that is no #CallHeader is invalid, a host without the row is
// unavailable, and an error of core ends the stream with its code.
func TestLogRefusesWhatIsNoRequest(t *testing.T) {
	refusing := NewInProcClient(&Server{OnLog: func(context.Context, string, []byte, []byte, func([]byte) error) ([]byte, error) {
		return nil, callerror.Errorf("denied", "not yours")
	}})
	for name, c := range map[string]struct {
		client pb.CharlyClient
		header string
		code   codes.Code
		want   string
	}{
		"no handler": {NewInProcClient(&Server{}), aHeader, codes.Unavailable, "does not answer the log row"},
		"no header":  {refusing, `{"call_id":`, codes.InvalidArgument, "#CallHeader"},
		"refused":    {refusing, aHeader, codes.PermissionDenied, "not yours"},
	} {
		_, _, err := framesOf(t, c.client, &pb.LogInput{Log: []byte(`{"identity":"web"}`), HeaderJson: []byte(c.header)})
		if status.Code(callerror.Answer(err)) != c.code || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %s: %s", name, err, c.code, c.want)
		}
	}
}

// TestCheckStreamHoldsAnArmToItsDefinition (D-PROTO-6, D-PROTO-10): a #Stream arm passes and anything else does not.
func TestCheckStreamHoldsAnArmToItsDefinition(t *testing.T) {
	for arm, ok := range map[string]bool{
		`{"chunk":{"stream":"stdout","data":"aGk="}}`: true,
		`{"exit":{"exit_status":0}}`:                  true,
		`{"chunk":{"stream":"terminal","data":""}}`:   false,
		`{}`: false,
		`[]`: false,
	} {
		if err := CheckStream([]byte(arm)); (err == nil) != ok {
			t.Errorf("%s: %v, want ok=%v", arm, err, ok)
		}
	}
}
