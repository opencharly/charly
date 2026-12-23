package hostsvc

import (
	"context"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestARequestTheTableRefusesIsAnsweredInvalid, naming the field, and nobody serves it (D-PROTO-6).
func TestARequestTheTableRefusesIsAnsweredInvalid(t *testing.T) {
	served := false
	serve := func(context.Context, []byte, []byte) ([]byte, error) { served = true; return []byte(`{}`), nil }
	tell := func(context.Context, []byte, []byte) error { served = true; return nil }
	s := &Server{OnProject: serve, OnClosure: serve, OnLease: serve, OnStep: serve, OnReport: tell, OnAudit: tell}
	ctx, wrong := t.Context(), []byte(`{"nonsense":1}`)
	for row, call := range map[string]func() error{
		"project": func() error { _, err := s.Project(ctx, &pb.ProjectInput{Project: wrong}); return err },
		"closure": func() error { _, err := s.Closure(ctx, &pb.ClosureInput{Closure: wrong}); return err },
		"lease":   func() error { _, err := s.Lease(ctx, &pb.LeaseInput{Lease: wrong}); return err },
		"step":    func() error { _, err := s.Step(ctx, &pb.StepInput{Step: wrong}); return err },
		"report":  func() error { _, err := s.Report(ctx, &pb.ReportInput{Report: wrong}); return err },
		"audit":   func() error { _, err := s.Audit(ctx, &pb.AuditInput{Audit: wrong}); return err },
		"get":     func() error { _, err := s.Get(ctx, &pb.GetInput{Get: wrong}); return err },
		"put":     func() error { _, err := s.Put(ctx, &pb.PutInput{Put: wrong}); return err },
		"commit":  func() error { _, err := s.Commit(ctx, &pb.CommitInput{Commit: wrong}); return err },
		"exec": func() error {
			return s.Exec(&fakeExecStream{ctx: ctx, toRecv: []*pb.TerminalFrame{{InputJson: wrong}}})
		},
	} {
		if err := call(); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "nonsense") {
			t.Errorf("%s: %v", row, err)
		}
	}
	if served {
		t.Error("a request the table refuses was served")
	}
}

// TestAnEmptyUserIsTheDeploymentsUser: an existing plugin sends the field empty (D-PLUG-9).
func TestAnEmptyUserIsTheDeploymentsUser(t *testing.T) {
	v := NewVenues()
	v.Register("web", "kind:pod", &fakeVenue{stdout: "hello"})
	s := &Server{Venues: v, ExecAllowed: func(context.Context, string, string, []byte) bool { return true }}
	st := &fakeExecStream{ctx: t.Context(), toRecv: []*pb.TerminalFrame{{InputJson: []byte(`{"identity":"web","command":["true"],"run_as":""}`)}}}
	if err := s.Exec(st); err != nil {
		t.Fatal(err)
	}
	if out, _, exit := arms(t, st.sent); out != "hello" || exit != 0 {
		t.Errorf("stdout %q, exit %d", out, exit)
	}
}
