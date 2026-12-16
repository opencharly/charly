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
			out, rerr := c.Validate(ctx, &pb.ValidateInput{Validate: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetValidate(), nil
		case "resolve":
			out, rerr := c.Resolve(ctx, &pb.ResolveInput{Resolve: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetResolve(), nil
		case "migrate":
			out, rerr := c.Migrate(ctx, &pb.MigrateInput{Migrate: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetMigrate(), nil
		case "build":
			out, rerr := c.Build(ctx, &pb.BuildInput{Build: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetBuild(), nil
		case "transition":
			out, rerr := c.Transition(ctx, &pb.TransitionInput{Transition: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetTransition(), nil
		case "status":
			out, rerr := c.Status(ctx, &pb.StatusInput{Status: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetStatus(), nil
		case "admit":
			out, rerr := c.Admit(ctx, &pb.AdmitInput{Admit: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetAdmit(), nil
		case "activate":
			out, rerr := c.Activate(ctx, &pb.ActivateInput{Activate: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetActivate(), nil
		case "venue":
			out, rerr := c.Venue(ctx, &pb.VenueInput{Venue: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetVenue(), nil
		case "grant":
			out, rerr := c.Grant(ctx, &pb.GrantInput{Grant: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetGrant(), nil
		case "check":
			out, rerr := c.Check(ctx, &pb.CheckInput{Check: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetCheck(), nil
		case "bind":
			out, rerr := c.Bind(ctx, &pb.BindInput{Bind: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetBind(), nil
		case "unbind":
			out, rerr := c.Unbind(ctx, &pb.UnbindInput{Unbind: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetUnbind(), nil
		case "call":
			out, rerr := c.Call(ctx, &pb.CallInput{Call: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetCall(), nil
		case "project":
			out, rerr := c.Project(ctx, &pb.ProjectInput{Project: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetProject(), nil
		case "report":
			out, rerr := c.Report(ctx, &pb.ReportInput{Report: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetReport(), nil
		case "audit":
			out, rerr := c.Audit(ctx, &pb.AuditInput{Audit: payload, HeaderJson: headerJSON})
			if rerr != nil {
				return nil, rerr
			}
			if e := rowErrorText(row, key, out.GetErrorJson()); e != nil {
				return nil, e
			}
			return out.GetAudit(), nil
		}
		return nil, errors.New("hostsvc: relay: unknown row " + strings.TrimSpace(row))
	}
}
