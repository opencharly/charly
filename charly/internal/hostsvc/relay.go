package hostsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
)

// Relay forwards one unary row a plugin sent to its host service to the key's owner (D-ROLE-3:
// core relays every request to the key's owner), once core permits it. The host service does not hold
// the plugin registry itself: core implements Relay over its registry and its permission checks, and
// the rows below forward through it.
//
// row is the method-table row name ("resolve", "validate", …, "call"), key the registry key the
// request's call header names (<role>:<word>), and payload the row's own opaque bytes. The reply
// is the owner's opaque bytes for that row; an error ends the call (answer).
type Relay func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error)

// callKey reads the registry key from the request's call header (the #CallHeader JSON).
func callKey(headerJSON []byte) (string, error) {
	var h struct {
		Key string `json:"key"`
	}
	if len(headerJSON) == 0 {
		return "", errors.New("relay request carries no call header")
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return "", fmt.Errorf("decode call header: %w", err)
	}
	if h.Key == "" {
		return "", errors.New("relay request's call header names no key")
	}
	return h.Key, nil
}

func (s *Server) relay(ctx context.Context, row string, headerJSON, payload []byte) ([]byte, error) {
	if s.Relay == nil {
		return nil, callerror.Errorf("unavailable", "%s: the host relays nothing", row)
	}
	key, err := callKey(headerJSON)
	if err != nil {
		return nil, callerror.Errorf("invalid", "%s", err)
	}
	reply, err := s.Relay(ctx, row, key, payload, headerJSON)
	return reply, callerror.Answer(err)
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

// hostRow answers a row core serves itself. serve gets the row's payload and the call header.
type hostRow func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)

// done is a row that answers nothing but that it is done.
func done(serve func(ctx context.Context, payload, headerJSON []byte) error) hostRow {
	if serve == nil {
		return nil
	}
	return func(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
		return []byte(`{}`), serve(ctx, payload, headerJSON)
	}
}

func (serve hostRow) answer(ctx context.Context, row string, payload, headerJSON []byte) ([]byte, error) {
	if serve == nil {
		return nil, callerror.Errorf("unavailable", "the host does not serve the %s row", row)
	}
	if err := CheckInput(row, payload); err != nil {
		return nil, err
	}
	out, err := serve(ctx, payload, headerJSON)
	if err != nil {
		return nil, callerror.Answer(err)
	}
	return out, nil
}

// Project answers the `project` host row (D-PROTO-13): the resolved value of a node.
func (s *Server) Project(ctx context.Context, in *pb.ProjectInput) (*pb.ProjectOutput, error) {
	out, err := hostRow(s.OnProject).answer(ctx, "project", in.GetProject(), in.GetHeaderJson())
	return &pb.ProjectOutput{Project: out}, err
}

// Closure answers the `closure` host row (D-PLUG-6): the plugin closure of the
// call's project, as core resolved it.
func (s *Server) Closure(ctx context.Context, in *pb.ClosureInput) (*pb.ClosureOutput, error) {
	out, err := hostRow(s.OnClosure).answer(ctx, "closure", in.GetClosure(), in.GetHeaderJson())
	return &pb.ClosureOutput{Closure: out}, err
}

// Lease answers the `lease` host row (D-HW-4): the lease records core holds,
// recovered or ended by name.
func (s *Server) Lease(ctx context.Context, in *pb.LeaseInput) (*pb.LeaseOutput, error) {
	out, err := hostRow(s.OnLease).answer(ctx, "lease", in.GetLease(), in.GetHeaderJson())
	return &pb.LeaseOutput{Lease: out}, err
}

// Step answers the `step` host row (D-PROTO-15): runs authored steps against a node.
func (s *Server) Step(ctx context.Context, in *pb.StepInput) (*pb.StepOutput, error) {
	out, err := hostRow(s.OnStep).answer(ctx, "step", in.GetStep(), in.GetHeaderJson())
	return &pb.StepOutput{Step: out}, err
}

// Report answers the `report` host row (D-PROTO-10): events, progress and diagnostics.
func (s *Server) Report(ctx context.Context, in *pb.ReportInput) (*pb.ReportOutput, error) {
	out, err := done(s.OnReport).answer(ctx, "report", in.GetReport(), in.GetHeaderJson())
	return &pb.ReportOutput{Report: out}, err
}

// Audit answers the `audit` host row (D-AUDIT-1): appends one audit record.
func (s *Server) Audit(ctx context.Context, in *pb.AuditInput) (*pb.AuditOutput, error) {
	out, err := done(s.OnAudit).answer(ctx, "audit", in.GetAudit(), in.GetHeaderJson())
	return &pb.AuditOutput{Audit: out}, err
}

var _ pb.CharlyServer = (*Server)(nil)
