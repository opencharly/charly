package hostsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	pb "github.com/opencharly/spec/proto"
)

// Relay forwards one unary row a plugin sent to its host service to the key's owner (D-ROLE-3:
// core relays every request to the key's owner, D-ROLE-7: under the caller's permissions). The
// host service does not hold the plugin registry itself: core implements Relay over its registry
// and the D-ROLE-7 checks, and the rows below forward through it.
//
// row is the method-table row name ("resolve", "validate", …, "call"), key the registry key the
// request's call header names (<role>:<word>), and payload the row's own opaque bytes. The reply
// is the owner's opaque bytes for that row; an error is returned as the call's error.
type Relay func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error)

// callKey reads the registry key from the request's call header (the #CallHeader JSON).
func callKey(headerJSON []byte) (string, error) {
	var h struct {
		Key string `json:"key"`
	}
	if len(headerJSON) == 0 {
		return "", errors.New("hostsvc: relay request carries no call header")
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return "", fmt.Errorf("hostsvc: decode call header: %w", err)
	}
	if h.Key == "" {
		return "", errors.New("hostsvc: relay request's call header names no key")
	}
	return h.Key, nil
}

func (s *Server) relay(ctx context.Context, row string, headerJSON, payload []byte) ([]byte, error) {
	if s.Relay == nil {
		return nil, fmt.Errorf("hostsvc: %s: host has no relay", row)
	}
	key, err := callKey(headerJSON)
	if err != nil {
		return nil, err
	}
	return s.Relay(ctx, row, key, payload, headerJSON)
}

// Validate forwards the `validate` row to the key's owner.
func (s *Server) Validate(ctx context.Context, in *pb.ValidateInput) (*pb.ValidateOutput, error) {
	out, err := s.relay(ctx, "validate", in.GetHeaderJson(), in.GetValidate())
	if err != nil {
		return nil, err
	}
	return &pb.ValidateOutput{Validate: out}, nil
}

// Resolve forwards the `resolve` row to the key's owner.
func (s *Server) Resolve(ctx context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	out, err := s.relay(ctx, "resolve", in.GetHeaderJson(), in.GetResolve())
	if err != nil {
		return nil, err
	}
	return &pb.ResolveOutput{Resolve: out}, nil
}

// Migrate forwards the `migrate` row to the key's owner.
func (s *Server) Migrate(ctx context.Context, in *pb.MigrateInput) (*pb.MigrateOutput, error) {
	out, err := s.relay(ctx, "migrate", in.GetHeaderJson(), in.GetMigrate())
	if err != nil {
		return nil, err
	}
	return &pb.MigrateOutput{Migrate: out}, nil
}

// Build forwards the `build` row to the key's owner.
func (s *Server) Build(ctx context.Context, in *pb.BuildInput) (*pb.BuildOutput, error) {
	out, err := s.relay(ctx, "build", in.GetHeaderJson(), in.GetBuild())
	if err != nil {
		return nil, err
	}
	return &pb.BuildOutput{Build: out}, nil
}

// Transition forwards the `transition` row to the key's owner.
func (s *Server) Transition(ctx context.Context, in *pb.TransitionInput) (*pb.TransitionOutput, error) {
	out, err := s.relay(ctx, "transition", in.GetHeaderJson(), in.GetTransition())
	if err != nil {
		return nil, err
	}
	return &pb.TransitionOutput{Transition: out}, nil
}

// Status forwards the `status` row to the key's owner.
func (s *Server) Status(ctx context.Context, in *pb.StatusInput) (*pb.StatusOutput, error) {
	out, err := s.relay(ctx, "status", in.GetHeaderJson(), in.GetStatus())
	if err != nil {
		return nil, err
	}
	return &pb.StatusOutput{Status: out}, nil
}

// Admit forwards the `admit` row to the key's owner.
func (s *Server) Admit(ctx context.Context, in *pb.AdmitInput) (*pb.AdmitOutput, error) {
	out, err := s.relay(ctx, "admit", in.GetHeaderJson(), in.GetAdmit())
	if err != nil {
		return nil, err
	}
	return &pb.AdmitOutput{Admit: out}, nil
}

// Activate forwards the `activate` row to the key's owner.
func (s *Server) Activate(ctx context.Context, in *pb.ActivateInput) (*pb.ActivateOutput, error) {
	out, err := s.relay(ctx, "activate", in.GetHeaderJson(), in.GetActivate())
	if err != nil {
		return nil, err
	}
	return &pb.ActivateOutput{Activate: out}, nil
}

// Venue forwards the `venue` row to the key's owner.
func (s *Server) Venue(ctx context.Context, in *pb.VenueInput) (*pb.VenueOutput, error) {
	out, err := s.relay(ctx, "venue", in.GetHeaderJson(), in.GetVenue())
	if err != nil {
		return nil, err
	}
	return &pb.VenueOutput{Venue: out}, nil
}

// Grant forwards the `grant` row to the key's owner.
func (s *Server) Grant(ctx context.Context, in *pb.GrantInput) (*pb.GrantOutput, error) {
	out, err := s.relay(ctx, "grant", in.GetHeaderJson(), in.GetGrant())
	if err != nil {
		return nil, err
	}
	return &pb.GrantOutput{Grant: out}, nil
}

// Check forwards the `check` row to the key's owner.
func (s *Server) Check(ctx context.Context, in *pb.CheckInput) (*pb.CheckOutput, error) {
	out, err := s.relay(ctx, "check", in.GetHeaderJson(), in.GetCheck())
	if err != nil {
		return nil, err
	}
	return &pb.CheckOutput{Check: out}, nil
}

// Bind forwards the `bind` row to the key's owner.
func (s *Server) Bind(ctx context.Context, in *pb.BindInput) (*pb.BindOutput, error) {
	out, err := s.relay(ctx, "bind", in.GetHeaderJson(), in.GetBind())
	if err != nil {
		return nil, err
	}
	return &pb.BindOutput{Bind: out}, nil
}

// Unbind forwards the `unbind` row to the key's owner.
func (s *Server) Unbind(ctx context.Context, in *pb.UnbindInput) (*pb.UnbindOutput, error) {
	out, err := s.relay(ctx, "unbind", in.GetHeaderJson(), in.GetUnbind())
	if err != nil {
		return nil, err
	}
	return &pb.UnbindOutput{Unbind: out}, nil
}

// Call forwards the `call` row to the key's owner.
func (s *Server) Call(ctx context.Context, in *pb.CallInput) (*pb.CallOutput, error) {
	out, err := s.relay(ctx, "call", in.GetHeaderJson(), in.GetCall())
	if err != nil {
		return nil, err
	}
	return &pb.CallOutput{Call: out}, nil
}

// rowErrorJSON renders a host row's #Error reply.
func rowErrorJSON(message string) []byte {
	b, _ := json.Marshal(map[string]string{"code": "unavailable", "message": message})
	return b
}

// Project answers the `project` host row (DESIGN §4.6): the resolved value of a node.
func (s *Server) Project(ctx context.Context, in *pb.ProjectInput) (*pb.ProjectOutput, error) {
	if s.OnProject == nil {
		return &pb.ProjectOutput{ErrorJson: rowErrorJSON("the host does not serve the project row")}, nil
	}
	out, err := s.OnProject(ctx, in.GetProject(), in.GetHeaderJson())
	if err != nil {
		return &pb.ProjectOutput{ErrorJson: rowErrorJSON(err.Error())}, nil
	}
	return &pb.ProjectOutput{Project: out}, nil
}

// Closure answers the `closure` host row (DESIGN §4.6, D-PLUG-6): the plugin closure of the
// call's project, as core resolved it.
func (s *Server) Closure(ctx context.Context, in *pb.ClosureInput) (*pb.ClosureOutput, error) {
	if s.OnClosure == nil {
		return &pb.ClosureOutput{ErrorJson: rowErrorJSON("the host does not serve the closure row")}, nil
	}
	out, err := s.OnClosure(ctx, in.GetClosure(), in.GetHeaderJson())
	if err != nil {
		return &pb.ClosureOutput{ErrorJson: rowErrorJSON(err.Error())}, nil
	}
	return &pb.ClosureOutput{Closure: out}, nil
}

// Lease answers the `lease` host row (DESIGN §4.6, D-HW-4): the lease records core holds,
// recovered or ended by name.
func (s *Server) Lease(ctx context.Context, in *pb.LeaseInput) (*pb.LeaseOutput, error) {
	if s.OnLease == nil {
		return &pb.LeaseOutput{ErrorJson: rowErrorJSON("the host does not serve the lease row")}, nil
	}
	out, err := s.OnLease(ctx, in.GetLease(), in.GetHeaderJson())
	if err != nil {
		return &pb.LeaseOutput{ErrorJson: rowErrorJSON(err.Error())}, nil
	}
	return &pb.LeaseOutput{Lease: out}, nil
}

// Step answers the `step` host row (DESIGN §4.6, D-PROTO-15): runs authored steps against a node.
func (s *Server) Step(ctx context.Context, in *pb.StepInput) (*pb.StepOutput, error) {
	if s.OnStep == nil {
		return &pb.StepOutput{ErrorJson: rowErrorJSON("the host does not serve the step row")}, nil
	}
	out, err := s.OnStep(ctx, in.GetStep(), in.GetHeaderJson())
	if err != nil {
		return &pb.StepOutput{ErrorJson: rowErrorJSON(err.Error())}, nil
	}
	return &pb.StepOutput{Step: out}, nil
}

// Report answers the `report` host row (DESIGN §4.6): events, progress and diagnostics.
func (s *Server) Report(ctx context.Context, in *pb.ReportInput) (*pb.ReportOutput, error) {
	if s.OnReport == nil {
		return &pb.ReportOutput{ErrorJson: rowErrorJSON("the host does not serve the report row")}, nil
	}
	if err := s.OnReport(ctx, in.GetReport(), in.GetHeaderJson()); err != nil {
		return &pb.ReportOutput{ErrorJson: rowErrorJSON(err.Error())}, nil
	}
	return &pb.ReportOutput{Report: []byte(`{}`)}, nil
}

// Audit answers the `audit` host row (DESIGN §4.6, D-AUDIT): appends one audit record.
func (s *Server) Audit(ctx context.Context, in *pb.AuditInput) (*pb.AuditOutput, error) {
	if s.OnAudit == nil {
		return &pb.AuditOutput{ErrorJson: rowErrorJSON("the host does not serve the audit row")}, nil
	}
	if err := s.OnAudit(ctx, in.GetAudit(), in.GetHeaderJson()); err != nil {
		return &pb.AuditOutput{ErrorJson: rowErrorJSON(err.Error())}, nil
	}
	return &pb.AuditOutput{Audit: []byte(`{}`)}, nil
}

var _ pb.CharlyServer = (*Server)(nil)
