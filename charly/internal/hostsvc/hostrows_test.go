package hostsvc

import (
	"context"
	"errors"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestHostRowsAnsweredByCore pins that project, report and audit are answered by the host's own
// callbacks (D-PROTO-12), never relayed to a plugin; and that an unwired row answers unavailable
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
	out, err := s.Project(context.Background(), &pb.ProjectInput{Project: []byte(`{"identity":"web"}`), HeaderJson: []byte(aHeader)})
	if err != nil || len(out.GetErrorJson()) != 0 || string(out.GetProject()) != `{"kind":"box","value":{}}` {
		t.Fatalf("Project = %+v err=%v", out, err)
	}
	rep, err := s.Report(context.Background(), &pb.ReportInput{Report: []byte(`{"call_id":"00000000000000000000000000000000","activity":"build","message":"begun"}`), HeaderJson: []byte(aHeader)})
	if err != nil || len(rep.GetErrorJson()) != 0 || string(rep.GetReport()) != `{}` || !gotReport {
		t.Fatalf("Report = %+v err=%v called=%v", rep, err, gotReport)
	}
	aud, err := s.Audit(context.Background(), &pb.AuditInput{Audit: []byte(anEvent), HeaderJson: []byte(aHeader)})
	if err != nil || len(aud.GetErrorJson()) != 0 || string(aud.GetAudit()) != `{}` || !gotAudit {
		t.Fatalf("Audit = %+v err=%v called=%v", aud, err, gotAudit)
	}

	empty := &Server{}
	if _, err := empty.Project(context.Background(), &pb.ProjectInput{}); status.Code(err) != codes.Unavailable {
		t.Error("an unwired project row must answer an #Error")
	}
	if _, err := empty.Report(context.Background(), &pb.ReportInput{}); status.Code(err) != codes.Unavailable {
		t.Error("an unwired report row must answer an #Error")
	}
	failing := &Server{OnAudit: func(context.Context, []byte, []byte) error { return errors.New("disk full") }}
	if _, err := failing.Audit(context.Background(), &pb.AuditInput{Audit: []byte(anEvent), HeaderJson: []byte(aHeader)}); status.Code(err) != codes.Internal {
		t.Error("a failing audit append must answer an #Error")
	}
}
