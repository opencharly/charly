package hostsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	pb "github.com/opencharly/spec/proto"
)

// Registry maps a registry key (`<role>:<word>[:<parent>]`, D-ROLE-6) to the pb.CharlyClient of
// the plugin that owns it. Core owns the registry; a relayed request resolves the key's owner here
// and calls the same row on it.
type Registry struct {
	mu      sync.RWMutex
	clients map[string]pb.CharlyClient
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{clients: map[string]pb.CharlyClient{}} }

// Register binds key to its owner's client.
func (r *Registry) Register(key string, c pb.CharlyClient) {
	r.mu.Lock()
	r.clients[key] = c
	r.mu.Unlock()
}

// Unregister removes key's owner.
func (r *Registry) Unregister(key string) {
	r.mu.Lock()
	delete(r.clients, key)
	r.mu.Unlock()
}

// Resolve returns the client that owns key.
func (r *Registry) Resolve(key string) (pb.CharlyClient, error) {
	r.mu.RLock()
	c, ok := r.clients[key]
	r.mu.RUnlock()
	if !ok || c == nil {
		return nil, fmt.Errorf("hostsvc: no provider owns %q", key)
	}
	return c, nil
}

// Authorizer decides whether a caller may send row to key (D-ROLE-7: an `api` key a caller lists
// under `need:` or `use:`, a `kind` method of a node in the call's project, …). Core supplies it;
// nil imposes no check (tests only).
type Authorizer func(ctx context.Context, row, key string) error

// rowErrorText turns a reply's error_json into an error, the same shape the plugin-side relay
// client decodes.
func rowErrorText(row, key string, raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return fmt.Errorf("hostsvc: relay %s %s: %s", row, key, string(raw))
	}
	return fmt.Errorf("hostsvc: relay %s %s: %s: %s", row, key, e.Code, e.Message)
}

// Relay returns the Relay over this registry: it authorizes, resolves key's owner and calls the
// row on that owner's client, returning the row's opaque reply bytes (a reply's error_json is
// returned as the error).
// relayUnary runs one unary row call, converting a transport error or the reply's #Error into
// an error and returning the reply's inner bytes.
func relayUnary[Out any](row, key string, call func() (*Out, error), errJSON func(*Out) []byte, value func(*Out) []byte) ([]byte, error) {
	out, err := call()
	if err != nil {
		return nil, err
	}
	if e := rowErrorText(row, key, errJSON(out)); e != nil {
		return nil, e
	}
	return value(out), nil
}

func (r *Registry) Relay(auth Authorizer) Relay {
	return func(ctx context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
		if auth != nil {
			if err := auth(ctx, row, key); err != nil {
				return nil, err
			}
		}
		c, err := r.Resolve(key)
		if err != nil {
			return nil, err
		}
		switch row {
		case "validate":
			return relayUnary(row, key, func() (*pb.ValidateOutput, error) {
				return c.Validate(ctx, &pb.ValidateInput{Validate: payload, HeaderJson: headerJSON})
			}, (*pb.ValidateOutput).GetErrorJson, (*pb.ValidateOutput).GetValidate)
		case "resolve":
			return relayUnary(row, key, func() (*pb.ResolveOutput, error) {
				return c.Resolve(ctx, &pb.ResolveInput{Resolve: payload, HeaderJson: headerJSON})
			}, (*pb.ResolveOutput).GetErrorJson, (*pb.ResolveOutput).GetResolve)
		case "migrate":
			return relayUnary(row, key, func() (*pb.MigrateOutput, error) {
				return c.Migrate(ctx, &pb.MigrateInput{Migrate: payload, HeaderJson: headerJSON})
			}, (*pb.MigrateOutput).GetErrorJson, (*pb.MigrateOutput).GetMigrate)
		case "build":
			return relayUnary(row, key, func() (*pb.BuildOutput, error) {
				return c.Build(ctx, &pb.BuildInput{Build: payload, HeaderJson: headerJSON})
			}, (*pb.BuildOutput).GetErrorJson, (*pb.BuildOutput).GetBuild)
		case "transition":
			return relayUnary(row, key, func() (*pb.TransitionOutput, error) {
				return c.Transition(ctx, &pb.TransitionInput{Transition: payload, HeaderJson: headerJSON})
			}, (*pb.TransitionOutput).GetErrorJson, (*pb.TransitionOutput).GetTransition)
		case "status":
			return relayUnary(row, key, func() (*pb.StatusOutput, error) {
				return c.Status(ctx, &pb.StatusInput{Status: payload, HeaderJson: headerJSON})
			}, (*pb.StatusOutput).GetErrorJson, (*pb.StatusOutput).GetStatus)
		case "admit":
			return relayUnary(row, key, func() (*pb.AdmitOutput, error) {
				return c.Admit(ctx, &pb.AdmitInput{Admit: payload, HeaderJson: headerJSON})
			}, (*pb.AdmitOutput).GetErrorJson, (*pb.AdmitOutput).GetAdmit)
		case "activate":
			return relayUnary(row, key, func() (*pb.ActivateOutput, error) {
				return c.Activate(ctx, &pb.ActivateInput{Activate: payload, HeaderJson: headerJSON})
			}, (*pb.ActivateOutput).GetErrorJson, (*pb.ActivateOutput).GetActivate)
		case "venue":
			return relayUnary(row, key, func() (*pb.VenueOutput, error) {
				return c.Venue(ctx, &pb.VenueInput{Venue: payload, HeaderJson: headerJSON})
			}, (*pb.VenueOutput).GetErrorJson, (*pb.VenueOutput).GetVenue)
		case "grant":
			return relayUnary(row, key, func() (*pb.GrantOutput, error) {
				return c.Grant(ctx, &pb.GrantInput{Grant: payload, HeaderJson: headerJSON})
			}, (*pb.GrantOutput).GetErrorJson, (*pb.GrantOutput).GetGrant)
		case "check":
			return relayUnary(row, key, func() (*pb.CheckOutput, error) {
				return c.Check(ctx, &pb.CheckInput{Check: payload, HeaderJson: headerJSON})
			}, (*pb.CheckOutput).GetErrorJson, (*pb.CheckOutput).GetCheck)
		case "bind":
			return relayUnary(row, key, func() (*pb.BindOutput, error) {
				return c.Bind(ctx, &pb.BindInput{Bind: payload, HeaderJson: headerJSON})
			}, (*pb.BindOutput).GetErrorJson, (*pb.BindOutput).GetBind)
		case "unbind":
			return relayUnary(row, key, func() (*pb.UnbindOutput, error) {
				return c.Unbind(ctx, &pb.UnbindInput{Unbind: payload, HeaderJson: headerJSON})
			}, (*pb.UnbindOutput).GetErrorJson, (*pb.UnbindOutput).GetUnbind)
		case "call":
			return relayUnary(row, key, func() (*pb.CallOutput, error) {
				return c.Call(ctx, &pb.CallInput{Call: payload, HeaderJson: headerJSON})
			}, (*pb.CallOutput).GetErrorJson, (*pb.CallOutput).GetCall)
		case "project":
			return relayUnary(row, key, func() (*pb.ProjectOutput, error) {
				return c.Project(ctx, &pb.ProjectInput{Project: payload, HeaderJson: headerJSON})
			}, (*pb.ProjectOutput).GetErrorJson, (*pb.ProjectOutput).GetProject)
		case "report":
			return relayUnary(row, key, func() (*pb.ReportOutput, error) {
				return c.Report(ctx, &pb.ReportInput{Report: payload, HeaderJson: headerJSON})
			}, (*pb.ReportOutput).GetErrorJson, (*pb.ReportOutput).GetReport)
		case "audit":
			return relayUnary(row, key, func() (*pb.AuditOutput, error) {
				return c.Audit(ctx, &pb.AuditInput{Audit: payload, HeaderJson: headerJSON})
			}, (*pb.AuditOutput).GetErrorJson, (*pb.AuditOutput).GetAudit)
		}
		return nil, errors.New("hostsvc: relay: unknown row " + strings.TrimSpace(row))
	}
}
