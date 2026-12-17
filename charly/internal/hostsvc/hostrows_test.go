package hostsvc

import (
	"context"
	"errors"
	"testing"

	pb "github.com/opencharly/spec/proto"
)

// TestHostRowsAnsweredByCore pins that project, report and audit are answered by the host's own
// callbacks (DESIGN §4.6), never relayed to a plugin; and that an unwired row answers unavailable
// with an #Error rather than a silent empty reply.
func TestHostRowsAnsweredByCore(t *testing.T) {
	var gotReport, gotAudit bool
	s := &Server{
		OnProject: func(_ context.Context, payload, _ []byte) ([]byte, error) {
			if string(payload) != `{"identity":"web"}` {
				t.Errorf("project payload = %s", payload)
			}
			return []byte(`{"kind":"box","value":{}}`), nil
		},
		OnReport: func(_ context.Context, payload, _ []byte) error { gotReport = len(payload) > 0; return nil },
		OnAudit:  func(_ context.Context, payload, _ []byte) error { gotAudit = len(payload) > 0; return nil },
	}
	out, err := s.Project(context.Background(), &pb.ProjectInput{Project: []byte(`{"identity":"web"}`)})
	if err != nil || len(out.GetErrorJson()) != 0 || string(out.GetProject()) != `{"kind":"box","value":{}}` {
		t.Fatalf("Project = %+v err=%v", out, err)
	}
	rep, err := s.Report(context.Background(), &pb.ReportInput{Report: []byte(`{"event":"progress"}`)})
	if err != nil || len(rep.GetErrorJson()) != 0 || string(rep.GetReport()) != `{}` || !gotReport {
		t.Fatalf("Report = %+v err=%v called=%v", rep, err, gotReport)
	}
	aud, err := s.Audit(context.Background(), &pb.AuditInput{Audit: []byte(`{"event":{}}`)})
	if err != nil || len(aud.GetErrorJson()) != 0 || string(aud.GetAudit()) != `{}` || !gotAudit {
		t.Fatalf("Audit = %+v err=%v called=%v", aud, err, gotAudit)
	}

	empty := &Server{}
	if o, _ := empty.Project(context.Background(), &pb.ProjectInput{}); len(o.GetErrorJson()) == 0 {
		t.Error("an unwired project row must answer an #Error")
	}
	if o, _ := empty.Report(context.Background(), &pb.ReportInput{}); len(o.GetErrorJson()) == 0 {
		t.Error("an unwired report row must answer an #Error")
	}
	failing := &Server{OnAudit: func(context.Context, []byte, []byte) error { return errors.New("disk full") }}
	if o, _ := failing.Audit(context.Background(), &pb.AuditInput{}); len(o.GetErrorJson()) == 0 {
		t.Error("a failing audit append must answer an #Error")
	}
}
