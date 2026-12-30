package hostsvc

import (
	"context"
	"encoding/json"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Relay answers one unary row a plugin sent for the key of another one (D-ROLE-3). The host service does not hold the
// plugin registry itself: core implements Relay over its registry and its judgement of the request. It has the owner of an api
// serve the call, and gives the owner of a node's kind only what core derived (D-ROLE-7).
//
// row is the method-table row name ("resolve", "validate", …, "call"), key the registry key the
// request's call header names (<role>:<word>), and payload the row's own opaque bytes. The reply
// is the row's opaque answer; an error ends the call (answer).
type Relay func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error)

func (s *Server) relay(ctx context.Context, row string, headerJSON, payload []byte) ([]byte, error) {
	if s.Relay == nil {
		return nil, callerror.Errorf("unavailable", "%s: the host relays nothing", row)
	}
	if err := check("#CallHeader", headerJSON); err != nil {
		return nil, err
	}
	var header spec.CallHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, callerror.Errorf("invalid", "#CallHeader: %s", err)
	}
	reply, err := s.Relay(ctx, row, string(header.Key), payload, headerJSON)
	return reply, callerror.Answer(err)
}

// Validate is the `validate` row, answered through Relay.
func (s *Server) Validate(ctx context.Context, in *pb.ValidateInput) (*pb.ValidateOutput, error) {
	out, err := s.relay(ctx, "validate", in.GetHeaderJson(), in.GetValidate())
	if err != nil {
		return nil, err
	}
	return &pb.ValidateOutput{Validate: out}, nil
}

// Resolve is the `resolve` row, answered through Relay.
func (s *Server) Resolve(ctx context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	out, err := s.relay(ctx, "resolve", in.GetHeaderJson(), in.GetResolve())
	if err != nil {
		return nil, err
	}
	return &pb.ResolveOutput{Resolve: out}, nil
}

// Migrate is the `migrate` row, answered through Relay.
func (s *Server) Migrate(ctx context.Context, in *pb.MigrateInput) (*pb.MigrateOutput, error) {
	out, err := s.relay(ctx, "migrate", in.GetHeaderJson(), in.GetMigrate())
	if err != nil {
		return nil, err
	}
	return &pb.MigrateOutput{Migrate: out}, nil
}

// Build is the `build` row, answered through Relay.
func (s *Server) Build(ctx context.Context, in *pb.BuildInput) (*pb.BuildOutput, error) {
	out, err := s.relay(ctx, "build", in.GetHeaderJson(), in.GetBuild())
	if err != nil {
		return nil, err
	}
	return &pb.BuildOutput{Build: out}, nil
}

// Status is the `status` row, answered through Relay.
func (s *Server) Status(ctx context.Context, in *pb.StatusInput) (*pb.StatusOutput, error) {
	out, err := s.relay(ctx, "status", in.GetHeaderJson(), in.GetStatus())
	if err != nil {
		return nil, err
	}
	return &pb.StatusOutput{Status: out}, nil
}

// Admit is the `admit` row, answered through Relay.
func (s *Server) Admit(ctx context.Context, in *pb.AdmitInput) (*pb.AdmitOutput, error) {
	out, err := s.relay(ctx, "admit", in.GetHeaderJson(), in.GetAdmit())
	if err != nil {
		return nil, err
	}
	return &pb.AdmitOutput{Admit: out}, nil
}

// Activate is the `activate` row, answered through Relay.
func (s *Server) Activate(ctx context.Context, in *pb.ActivateInput) (*pb.ActivateOutput, error) {
	out, err := s.relay(ctx, "activate", in.GetHeaderJson(), in.GetActivate())
	if err != nil {
		return nil, err
	}
	return &pb.ActivateOutput{Activate: out}, nil
}

// Venue is the `venue` row, answered through Relay.
func (s *Server) Venue(ctx context.Context, in *pb.VenueInput) (*pb.VenueOutput, error) {
	out, err := s.relay(ctx, "venue", in.GetHeaderJson(), in.GetVenue())
	if err != nil {
		return nil, err
	}
	return &pb.VenueOutput{Venue: out}, nil
}

// Grant is the `grant` row, answered through Relay.
func (s *Server) Grant(ctx context.Context, in *pb.GrantInput) (*pb.GrantOutput, error) {
	out, err := s.relay(ctx, "grant", in.GetHeaderJson(), in.GetGrant())
	if err != nil {
		return nil, err
	}
	return &pb.GrantOutput{Grant: out}, nil
}

// Read is the `read` row, answered through Relay.
func (s *Server) Read(ctx context.Context, in *pb.ReadInput) (*pb.ReadOutput, error) {
	out, err := s.relay(ctx, "read", in.GetHeaderJson(), in.GetRead())
	if err != nil {
		return nil, err
	}
	return &pb.ReadOutput{Read: out}, nil
}

// Write is the `write` row, answered through Relay.
func (s *Server) Write(ctx context.Context, in *pb.WriteInput) (*pb.WriteOutput, error) {
	out, err := s.relay(ctx, "write", in.GetHeaderJson(), in.GetWrite())
	if err != nil {
		return nil, err
	}
	return &pb.WriteOutput{Write: out}, nil
}

// Enumerate is the `enumerate` row, answered through Relay.
func (s *Server) Enumerate(ctx context.Context, in *pb.EnumerateInput) (*pb.EnumerateOutput, error) {
	out, err := s.relay(ctx, "enumerate", in.GetHeaderJson(), in.GetEnumerate())
	if err != nil {
		return nil, err
	}
	return &pb.EnumerateOutput{Enumerate: out}, nil
}

// Erase is the `erase` row, answered through Relay.
func (s *Server) Erase(ctx context.Context, in *pb.EraseInput) (*pb.EraseOutput, error) {
	out, err := s.relay(ctx, "erase", in.GetHeaderJson(), in.GetErase())
	if err != nil {
		return nil, err
	}
	return &pb.EraseOutput{Erase: out}, nil
}

// Check is the `check` row, answered through Relay.
func (s *Server) Check(ctx context.Context, in *pb.CheckInput) (*pb.CheckOutput, error) {
	out, err := s.relay(ctx, "check", in.GetHeaderJson(), in.GetCheck())
	if err != nil {
		return nil, err
	}
	return &pb.CheckOutput{Check: out}, nil
}

// Bind is the `bind` row, answered through Relay.
func (s *Server) Bind(ctx context.Context, in *pb.BindInput) (*pb.BindOutput, error) {
	out, err := s.relay(ctx, "bind", in.GetHeaderJson(), in.GetBind())
	if err != nil {
		return nil, err
	}
	return &pb.BindOutput{Bind: out}, nil
}

// Unbind is the `unbind` row, answered through Relay.
func (s *Server) Unbind(ctx context.Context, in *pb.UnbindInput) (*pb.UnbindOutput, error) {
	out, err := s.relay(ctx, "unbind", in.GetHeaderJson(), in.GetUnbind())
	if err != nil {
		return nil, err
	}
	return &pb.UnbindOutput{Unbind: out}, nil
}

// Call is the `call` row, answered through Relay.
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
	if err := readRequest(row, headerJSON, payload, new(any)); err != nil {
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

var _ pb.CharlyServer = (*Server)(nil)
