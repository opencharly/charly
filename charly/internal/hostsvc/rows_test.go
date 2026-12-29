package hostsvc

import (
	"context"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// aStep is a #StepInput.
const aStep = `{"node":"web","step":[]}`

// The `closure` and `step` rows (D-PROTO-12) are rows core owns: a host that serves one answers
// with the callback's bytes, and a host that does not answers `unavailable`, like every row that
// has no callback.

func TestClosureRowAnswersTheCallbackOrUnavailable(t *testing.T) {
	var s Server
	out, err := s.Closure(context.Background(), &pb.ClosureInput{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("a host with no OnClosure must answer the row unavailable: err=%v out=%v", err, out)
	}
	s.OnClosure = func(context.Context, []byte, []byte) ([]byte, error) { return []byte(`{"plugin":[]}`), nil }
	out, err = s.Closure(context.Background(), &pb.ClosureInput{Closure: []byte(`{}`), HeaderJson: []byte(aHeader)})
	if err != nil || string(out.GetClosure()) != `{"plugin":[]}` || len(out.GetErrorJson()) != 0 {
		t.Fatalf("the callback's bytes must be the reply: err=%v out=%v", err, out)
	}
}

func TestStepRowAnswersTheCallbackOrUnavailable(t *testing.T) {
	var s Server
	out, err := s.Step(context.Background(), &pb.StepInput{})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("a host with no OnStep must answer the row unavailable: err=%v out=%v", err, out)
	}
	s.OnStep = func(context.Context, []byte, []byte) ([]byte, error) { return []byte(`{"result":[]}`), nil }
	out, err = s.Step(context.Background(), &pb.StepInput{Step: []byte(aStep), HeaderJson: []byte(aHeader)})
	if err != nil || string(out.GetStep()) != `{"result":[]}` || len(out.GetErrorJson()) != 0 {
		t.Fatalf("the callback's bytes must be the reply: err=%v out=%v", err, out)
	}
}

func TestInProcClientServesTheClosureAndStepRows(t *testing.T) {
	s := &Server{OnClosure: func(context.Context, []byte, []byte) ([]byte, error) { return []byte(`{"plugin":[]}`), nil }}
	c := &inprocClient{srv: s}
	if out, err := c.Closure(context.Background(), &pb.ClosureInput{Closure: []byte(`{}`), HeaderJson: []byte(aHeader)}); err != nil || string(out.GetClosure()) != `{"plugin":[]}` {
		t.Fatalf("the in-process client must reach the closure row: err=%v out=%v", err, out)
	}
	if out, err := c.Step(context.Background(), &pb.StepInput{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("the in-process client must reach the step row, unserved: err=%v out=%v", err, out)
	}
}

// TestAHostWithoutALocalDocument (D-PROTO-19): get and put answer `unavailable`.
func TestAHostWithoutALocalDocument(t *testing.T) {
	client := overWire(t, &Server{})
	header := []byte(aHeader)
	_, get := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"local_document":{}}`), HeaderJson: header})
	_, put := client.Put(t.Context(), &pb.PutInput{Put: []byte(`{"key":{},"local_document":{"content":"","read":"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}}`), HeaderJson: header})
	for _, err := range []error{get, put} {
		if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "serves no local document") {
			t.Errorf("%v, want unavailable", err)
		}
	}
	if _, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"publication":{"identity":"web"}}`), HeaderJson: header}); status.Code(err) != codes.Unavailable {
		t.Errorf("a host that answers no publication: %v", err)
	}
}
