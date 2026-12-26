package hostsvc

import (
	"context"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// rowsOf calls each row of s with a header and a request.
func rowsOf(ctx context.Context, s *Server) map[string]func(header, request []byte) error {
	return map[string]func(header, request []byte) error{
		"project": func(header, request []byte) error {
			_, err := s.Project(ctx, &pb.ProjectInput{Project: request, HeaderJson: header})
			return err
		},
		"closure": func(header, request []byte) error {
			_, err := s.Closure(ctx, &pb.ClosureInput{Closure: request, HeaderJson: header})
			return err
		},
		"lease": func(header, request []byte) error {
			_, err := s.Lease(ctx, &pb.LeaseInput{Lease: request, HeaderJson: header})
			return err
		},
		"step": func(header, request []byte) error {
			_, err := s.Step(ctx, &pb.StepInput{Step: request, HeaderJson: header})
			return err
		},
		"report": func(header, request []byte) error {
			_, err := s.Report(ctx, &pb.ReportInput{Report: request, HeaderJson: header})
			return err
		},
		"audit": func(header, request []byte) error {
			_, err := s.Audit(ctx, &pb.AuditInput{Audit: request, HeaderJson: header})
			return err
		},
		"get": func(header, request []byte) error {
			_, err := s.Get(ctx, &pb.GetInput{Get: request, HeaderJson: header})
			return err
		},
		"put": func(header, request []byte) error {
			_, err := s.Put(ctx, &pb.PutInput{Put: request, HeaderJson: header})
			return err
		},
		"commit": func(header, request []byte) error {
			_, err := s.Commit(ctx, &pb.CommitInput{Commit: request, HeaderJson: header})
			return err
		},
		"resolve": func(header, request []byte) error {
			_, err := s.Resolve(ctx, &pb.ResolveInput{Resolve: request, HeaderJson: header})
			return err
		},
		"check": func(header, request []byte) error {
			_, err := s.Check(ctx, &pb.CheckInput{Check: request, HeaderJson: header})
			return err
		},
		"call": func(header, request []byte) error {
			_, err := s.Call(ctx, &pb.CallInput{Call: request, HeaderJson: header})
			return err
		},
		"exec": func(header, request []byte) error {
			return s.Exec(&fakeExecStream{ctx: ctx, toRecv: []*pb.TerminalFrame{{InputJson: request, HeaderJson: header}}})
		},
	}
}

// TestAWrongMessageIsAnsweredInvalid, naming the definition and the field, and nobody serves it (D-PROTO-6): a request
// its row refuses, and one whose header is none. What the relay passes on is checked by the one it is passed to.
func TestAWrongMessageIsAnsweredInvalid(t *testing.T) {
	served := false
	serve := func(context.Context, []byte, []byte) ([]byte, error) { served = true; return []byte(`{}`), nil }
	tell := func(context.Context, []byte, []byte) error { served = true; return nil }
	s := &Server{OnProject: serve, OnClosure: serve, OnLease: serve, OnStep: serve, OnReport: tell, OnAudit: tell,
		Relay: func(context.Context, string, string, []byte, []byte) ([]byte, error) {
			served = true
			return []byte(`{}`), nil
		}}
	relayed := map[string]bool{"resolve": true, "check": true, "call": true}
	for row, call := range rowsOf(t.Context(), s) {
		if !relayed[row] {
			if err := call([]byte(aHeader), []byte(`{"nonsense":1}`)); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "nonsense") {
				t.Errorf("%s: %v", row, err)
			}
		}
		for wrong, header := range map[string]string{
			"no valid JSON": ``,
			"nonsense":      strings.Replace(aHeader, `{`, `{"nonsense":1,`, 1),
			"deadline":      strings.Replace(aHeader, `"60s"`, `"never"`, 1),
			"project":       strings.Replace(aHeader, `"project":`, `"project":5,"was":`, 1),
			"call_id":       strings.Replace(aHeader, `0123456789`, ``, 1),
		} {
			if err := call([]byte(header), []byte(`{}`)); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "#CallHeader: ") || !strings.Contains(err.Error(), wrong) {
				t.Errorf("%s, a header with a wrong %s: %v", row, wrong, err)
			}
		}
	}
	if served {
		t.Error("a request that is refused was served")
	}
}

// TestExecRefusesAnEmptyText, which `#ExecInput` does not allow, before the command runs.
func TestExecRefusesAnEmptyText(t *testing.T) {
	v := NewVenues()
	v.Register("web", &fakeVenue{stdout: "hello"})
	s := &Server{Venues: v, ExecCall: anyCall}
	for field, request := range map[string]string{
		"run_as":  `{"identity":"web","command":["true"],"run_as":""}`,
		"command": `{"identity":"web","command":["printf",""]}`,
	} {
		st := &fakeExecStream{ctx: t.Context(), toRecv: []*pb.TerminalFrame{{InputJson: []byte(request), HeaderJson: []byte(aHeader)}}}
		if err := s.Exec(st); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), field) || len(st.sent) != 0 {
			t.Errorf("%s: %v, %d frames", field, err, len(st.sent))
		}
	}
}

// TestAMessageIsReadStrictly, a request and an answer alike, and what is no JSON never ends core (D-PROTO-6).
func TestAMessageIsReadStrictly(t *testing.T) {
	for name, c := range map[string]struct{ message, want string }{
		"nothing":            {``, "no valid JSON"},
		"cut off":            {`{"diagnostic":[`, "no valid JSON, or a field twice at /diagnostic"},
		"more after it":      {`{"diagnostic":[]} {}`, "more than one JSON value"},
		"no UTF-8":           {"{\"diagnostic\":[{\"severity\":\"error\",\"message\":\"\xff\"}]}", "no valid JSON, or a field twice at /diagnostic/0/message"},
		"a field twice":      {`{"diagnostic":[],"diagnostic":[]}`, "no valid JSON, or a field twice at /diagnostic"},
		"one inside twice":   {`{"diagnostic":[{"severity":"error","message":"a","message":"a"}]}`, "no valid JSON, or a field twice at /diagnostic/0/message"},
		"twice, one escaped": {`{"diagnostic":[],"\u0064iagnostic":[]}`, "no valid JSON, or a field twice at /diagnostic"},
	} {
		for direction, err := range map[string]error{"request": CheckInput("get", []byte(c.message)), "answer": CheckOutput("validate", []byte(c.message))} {
			if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), ": "+c.want) {
				t.Errorf("%s, %s: %v; want %q", name, direction, err, c.want)
			}
		}
	}
	if err := CheckOutput("validate", []byte(` {"diagnostic":[{"severity":"error","message":"\u00e4"}]} `)); err != nil {
		t.Error(err)
	}
	if err := CheckOutput("validate", []byte(`{"diagnostic":[{"severity":"error","message":"a","message":"b"}]}`)); err == nil || !strings.Contains(err.Error(), "/diagnostic/0/message") {
		t.Errorf("the error names no place: %v", err)
	}
}

// TestARefusalNamesThePlaceAndNoValue: what is wrong may be a secret (D-SEC-1).
func TestARefusalNamesThePlaceAndNoValue(t *testing.T) {
	for name, c := range map[string]struct{ message, want string }{
		"a wrong type":    {`{"diagnostic":[{"severity":"error","message":4711}]}`, "method.validate.output: diagnostic.0.message: it has a value the definition does not allow"},
		"a missing field": {`{"diagnostic":[{"severity":"error"}]}`, "diagnostic.0.message: field is required but not present"},
		"an extra field":  {`{"diagnostic":[],"more":4711}`, "more: field not allowed"},
	} {
		err := CheckOutput("validate", []byte(c.message))
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "4711") {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
	const secret = `{"name":{"secret":"key"},"value":4711}`
	if err := CheckInput("put", []byte(secret)); err == nil || strings.Contains(err.Error(), "4711") {
		t.Errorf("a secret of the wrong type: %v", err)
	}
	if err := CheckInput("absent", []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "method.absent.input does not exist") {
		t.Errorf("a method the table does not have: %v", err)
	}
}
