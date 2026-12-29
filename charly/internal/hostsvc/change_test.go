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

// framesOfChange reads a streaming change row to its end: each frame's arm and its output, as the wire carries them.
func framesOfChange(t *testing.T, open func() (grpcStream, error)) (arms []string, reply string, err error) {
	t.Helper()
	stream, err := open()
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

// grpcStream is the client side a streaming change row reads through.
type grpcStream interface {
	Recv() (*pb.StreamFrame, error)
}

// TestTransitionHandsTheCallerRequestToCore (D-PROTO-1, D-ROLE-7): the handler hands the row, the key the header
// names, the caller's #TransitionRequest and the call header to core, and answers the row's output, #Done.
func TestTransitionHandsTheCallerRequestToCore(t *testing.T) {
	var got []string
	client := NewInProcClient(&Server{OnChange: func(_ context.Context, method, key string, payload, headerJSON []byte, send func([]byte) error) ([]byte, error) {
		got = append(got, method, key, string(payload), string(headerJSON))
		if send != nil {
			t.Errorf("transition has no stream to send to")
		}
		return []byte(`{}`), nil
	}})
	out, err := client.Transition(t.Context(), &pb.TransitionInput{Transition: []byte(`{"identity":"web","to":"running"}`), HeaderJson: []byte(aHeader)})
	if err != nil || string(out.GetTransition()) != `{}` {
		t.Fatalf("%v, %v", out, err)
	}
	if len(got) != 4 || got[0] != "transition" || got[1] != "kind:pod" || got[2] != `{"identity":"web","to":"running"}` || got[3] != aHeader {
		t.Errorf("core was handed %q", got)
	}
}

// TestTheStreamingChangeRowsRelayTheirStreamsAndEndWithTheirOutput (D-PROTO-1, D-PROTO-10): realize, capture and
// restore hand the row name, the key, the caller's request and the call header to core, send each arm in a frame of
// its own and the row's output in the last frame, alone.
func TestTheStreamingChangeRowsRelayTheirStreamsAndEndWithTheirOutput(t *testing.T) {
	for name, c := range map[string]struct {
		method  string
		payload string
		output  string
		open    func(pb.CharlyClient) (grpcStream, error)
	}{
		"realize": {method: "realize", payload: `{"identity":"web"}`, output: `{"venue":{"pod":"c1","access":["exec"]}}`,
			open: func(c pb.CharlyClient) (grpcStream, error) {
				return c.Realize(t.Context(), &pb.RealizeInput{Realize: []byte(`{"identity":"web"}`), HeaderJson: []byte(aHeader)})
			}},
		"capture": {method: "capture", payload: `{"identity":"web","capture":"filesystem"}`, output: `{"artifact":{"form":"image","digest":"sha256:aa"}}`,
			open: func(c pb.CharlyClient) (grpcStream, error) {
				return c.Capture(t.Context(), &pb.CaptureInput{Capture: []byte(`{"identity":"web","capture":"filesystem"}`), HeaderJson: []byte(aHeader)})
			}},
		"restore": {method: "restore", payload: `{"identity":"web","from":"shot"}`, output: `{}`,
			open: func(c pb.CharlyClient) (grpcStream, error) {
				return c.Restore(t.Context(), &pb.RestoreInput{Restore: []byte(`{"identity":"web","from":"shot"}`), HeaderJson: []byte(aHeader)})
			}},
	} {
		var got []string
		client := NewInProcClient(&Server{OnChange: func(_ context.Context, method, key string, payload, headerJSON []byte, send func([]byte) error) ([]byte, error) {
			got = append(got, method, key, string(payload), string(headerJSON))
			if err := send([]byte(`{"chunk":{"stream":"stdout","data":"aGk="}}`)); err != nil {
				return nil, err
			}
			return []byte(c.output), nil
		}})
		arms, reply, err := framesOfChange(t, func() (grpcStream, error) {
			s, err := c.open(client)
			return s, err
		})
		if err != nil || reply != c.output || len(arms) != 1 || arms[0] != `{"chunk":{"stream":"stdout","data":"aGk="}}` {
			t.Errorf("%s: arms %q, output %q, %v", name, arms, reply, err)
		}
		if len(got) != 4 || got[0] != c.method || got[1] != "kind:pod" || got[2] != c.payload || got[3] != aHeader {
			t.Errorf("%s: core was handed %q", name, got)
		}
	}
}

// TestAChangeRowRefusesWhatIsNoRequest (D-PROTO-6): a header that is no #CallHeader is invalid, a host without the
// rows is unavailable, and an error of core ends the row with its code.
func TestAChangeRowRefusesWhatIsNoRequest(t *testing.T) {
	refusing := NewInProcClient(&Server{OnChange: func(context.Context, string, string, []byte, []byte, func([]byte) error) ([]byte, error) {
		return nil, callerror.Errorf("invalid", "not yours")
	}})
	for name, c := range map[string]struct {
		client pb.CharlyClient
		header string
		code   codes.Code
		want   string
	}{
		"no handler": {NewInProcClient(&Server{}), aHeader, codes.Unavailable, "does not answer the transition row"},
		"no header":  {refusing, `{"call_id":`, codes.InvalidArgument, "#CallHeader"},
		"refused":    {refusing, aHeader, codes.InvalidArgument, "not yours"},
	} {
		_, err := c.client.Transition(t.Context(), &pb.TransitionInput{Transition: []byte(`{"identity":"web","to":"running"}`), HeaderJson: []byte(c.header)})
		if status.Code(callerror.Answer(err)) != c.code || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s transition: %v; want %s: %s", name, err, c.code, c.want)
		}
		_, _, err = framesOfChange(t, func() (grpcStream, error) {
			return c.client.Realize(t.Context(), &pb.RealizeInput{Realize: []byte(`{"identity":"web"}`), HeaderJson: []byte(c.header)})
		})
		ok := c.code == codes.Unavailable && strings.Contains(err.Error(), "does not answer the realize row") ||
			c.code != codes.Unavailable && status.Code(callerror.Answer(err)) == c.code && strings.Contains(err.Error(), c.want)
		if err == nil || !ok {
			t.Errorf("%s realize: %v; want %s: %s", name, err, c.code, c.want)
		}
	}
}
