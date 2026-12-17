package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// provider_rows.go — the ONE adapter between charly's internal Operation envelope and the
// released method-table service (DESIGN §4.2, D-PROTO-1, D-ROLE-2): one row per method, typed
// messages, the call header in header_json. A Provider in either placement (out-of-process
// go-plugin connection, or compiled-in in-proc) holds a pb.CharlyClient and sends each
// Operation to the row its selector names.
//
// The selectors below are charly-internal: they never cross the wire (the wire carries the row).

const (
	opLoad                    = "load"
	opResolve                 = "resolve"
	opValidate                = "validate"
	opMigrate                 = "migrate"
	opBuild                   = "build"
	opCheck                   = "check"
	opRun                     = "run"
	opEmit                    = "emit"
	opExecute                 = "execute"
	opContent                 = "content"
	opReverse                 = "reverse"
	opCollectContext          = "collect-context"
	opPreresolve              = "preresolve"
	opDeployDispatch          = "deploy-dispatch"
	opResolveEndpoint         = "resolve-endpoint"
	opResolveGraphicsEndpoint = "resolve-graphics-endpoint"
	opResolveImageLabel       = "resolve-image-label"
	opDrainEndpointCleanups   = "drain-endpoint-cleanups"
)

// callHeader is the #CallHeader core sends with every row call (D-PROTO-12): the call's id,
// the registry key of the word called ("<role>:<word>[:<parent>]", D-ROLE-6), and the budget.
type callHeader struct {
	CallID   string `json:"call_id"`
	Key      string `json:"key"`
	Project  string `json:"project,omitempty"`
	Deadline string `json:"deadline,omitempty"`
	Grace    string `json:"grace,omitempty"`
}

var rowCallSeq atomic.Uint64

// rowHeader builds the header_json of one core-initiated call to key.
func rowHeader(key, identity string, deadline time.Time) ([]byte, error) {
	callID := fmt.Sprintf("charly-%d", rowCallSeq.Add(1))
	project := currentProjectDigest()
	recordCoreCall(callID, key, project, identity)
	h := callHeader{CallID: callID, Key: key, Project: project}
	if !deadline.IsZero() {
		h.Deadline = deadline.UTC().Format(time.RFC3339Nano)
		h.Grace = "10s"
	}
	return json.Marshal(h)
}

// rowError decodes a reply's error_json (#Error, D-PROTO-7) into a Go error, naming method and key.
func rowError(method, key string, raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return fmt.Errorf("%s %s: %s", method, key, string(raw))
	}
	if e.Code == "" {
		return fmt.Errorf("%s %s: %s", method, key, e.Message)
	}
	return fmt.Errorf("%s %s: %s: %s", method, key, e.Code, e.Message)
}

// rowKey is the registry key a call to (class, word, parent) carries in its call header.
func rowKey(class ProviderClass, word, parent string) string {
	return providerKey(class, word, parent)
}

// nodeInput builds the #NodeInput a kind row takes: the node identity, its body (the operation's
// params, an object) and its linked references (none at this call).
func nodeInput(identity, word string, params json.RawMessage) (json.RawMessage, error) {
	id := identity
	if id == "" {
		id = word
	}
	body := spec.Opaque{}
	if len(params) > 0 && string(params) != "null" {
		if err := json.Unmarshal(params, &body); err != nil {
			return nil, fmt.Errorf("operation params are not an object: %w", err)
		}
	}
	in, err := json.Marshal(spec.NodeInput{Identity: spec.Ref(id), Body: body, Reference: map[string]spec.Resolved{}})
	if err != nil {
		return nil, err
	}
	return in, nil
}

// unwrapResolve returns the value of a #ResolveOutput reply as the Result JSON.
func unwrapResolve(raw []byte) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out spec.ResolveOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode #ResolveOutput: %w", err)
	}
	if out.Value == nil {
		return nil, nil
	}
	return json.Marshal(out.Value)
}

// invokeRow sends one row of the method table to a plugin's Charly service and returns the row's
// payload JSON (the reply's inner bytes), or the #Error it carries (D-PROTO-7).
//
// class, word and parent name the registry key in the call header; identity is the authored node
// identity a kind row takes (#NodeInput.identity); op is the internal selector and params the
// operation's payload JSON.
func invokeRow(ctx context.Context, client pb.CharlyClient, class ProviderClass, word, parent, identity, op string, params, env json.RawMessage) (json.RawMessage, error) {
	key := rowKey(class, word, parent)
	deadline, _ := ctx.Deadline()
	hdr, err := rowHeader(key, identity, deadline)
	if err != nil {
		return nil, err
	}
	rowName := op
	payload := params
	switch op {
	case opLoad:
		rowName = opResolve
	case opEmit, opExecute, opContent, opReverse, opCollectContext, opPreresolve, opDeployDispatch,
		opResolveEndpoint, opResolveGraphicsEndpoint, opResolveImageLabel, opDrainEndpointCleanups:
		return nil, fmt.Errorf("%s %s: operation %q has no row in the method table (DESIGN §4.2)", "charly", key, op)
	}
	if op == opRun && class != ClassCommand {
		return nil, fmt.Errorf("charly %s: the run row belongs to a subcommand; %s:%s has no run method", key, class, word)
	}
	if class == ClassKind && op == opLoad && len(env) > 0 {
		// A host-predecoded standalone value (the candy box⊻layer factory and the substrate
		// kinds) travels in the operation's structural env; the resolve row takes it as the
		// node body (D-ROLE-2, D-PROTO-1).
		var sl spec.StructuralKindLoadEnv
		if uerr := json.Unmarshal(env, &sl); uerr != nil {
			return nil, fmt.Errorf("%s %s: decode structural env: %w", rowName, key, uerr)
		}
		if sl.Standalone != nil && len(sl.Standalone.Body) > 0 {
			params = sl.Standalone.Body
		}
	}
	if class == ClassKind && (rowName == opResolve || rowName == opValidate || rowName == "status" || rowName == "venue") {
		payload, err = nodeInput(identity, word, params)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", rowName, key, err)
		}
	}
	if class == ClassKind && rowName == opMigrate {
		body := spec.Opaque{}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &body); err != nil {
				return nil, fmt.Errorf("migrate %s: params: %w", key, err)
			}
		}
		id := identity
		if id == "" {
			id = word
		}
		payload, err = json.Marshal(map[string]any{"identity": id, "body": body})
		if err != nil {
			return nil, err
		}
	}

	return invokeRowRaw(ctx, client, key, rowName, payload, hdr)
}

// runTerminalRow drives a `run` row (a subcommand's bidirectional terminal, D-PROTO-10): the
// first client frame carries the #RunInput and the call header, later stdin chunks follow; the
// server's chunk frames are written to this process's stdout/stderr and the exit frame ends the
// call.
func runTerminalRow(ctx context.Context, client pb.CharlyClient, key string, hdr []byte, payload json.RawMessage) (json.RawMessage, error) {
	stream, err := client.Run(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.Send(&pb.TerminalFrame{InputJson: payload, HeaderJson: hdr}); err != nil {
		return nil, err
	}
	exit := 0
	for {
		frame, rerr := stream.Recv()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
		if len(frame.GetStreamJson()) == 0 {
			if len(frame.GetCallId()) == 0 {
				break
			}
			continue
		}
		var arm struct {
			Chunk *struct {
				Stream string `json:"stream"`
				Data   string `json:"data"`
			} `json:"chunk"`
			Exit *struct {
				ExitStatus int `json:"exit_status"`
			} `json:"exit"`
		}
		if err := json.Unmarshal(frame.GetStreamJson(), &arm); err != nil {
			return nil, fmt.Errorf("run %s: decode stream frame: %w", key, err)
		}
		if arm.Exit != nil {
			exit = arm.Exit.ExitStatus
			continue
		}
		if arm.Chunk != nil {
			data, derr := base64.StdEncoding.DecodeString(arm.Chunk.Data)
			if derr != nil {
				return nil, fmt.Errorf("run %s: decode chunk: %w", key, derr)
			}
			if arm.Chunk.Stream == "stderr" {
				_, _ = os.Stderr.Write(data)
			} else {
				_, _ = os.Stdout.Write(data)
			}
		}
	}
	if exit != 0 {
		return nil, fmt.Errorf("run %s: exited with status %d", key, exit)
	}
	return nil, nil
}

// invokeUnaryRow sends one unary row to the Charly service, converting a transport error or the
// reply's #Error into an error and returning the reply's inner bytes.
func invokeUnaryRow[Out any](row, key string, call func() (*Out, error), errJSON func(*Out) []byte, value func(*Out) []byte) (json.RawMessage, error) {
	out, err := call()
	if err != nil {
		return nil, err
	}
	if err := rowError(row, key, errJSON(out)); err != nil {
		return nil, err
	}
	return json.RawMessage(value(out)), nil
}

// invokeRowRaw sends one named row to the Charly service with the given header and returns the
// row's payload JSON (the reply's inner bytes), or the #Error it carries (D-PROTO-7).
func invokeRowRaw(ctx context.Context, client pb.CharlyClient, key, row string, payload, hdr []byte) (json.RawMessage, error) {
	switch row {
	case opResolve:
		raw, err := invokeUnaryRow(row, key, func() (*pb.ResolveOutput, error) {
			return client.Resolve(ctx, &pb.ResolveInput{Resolve: payload, HeaderJson: hdr})
		}, (*pb.ResolveOutput).GetErrorJson, (*pb.ResolveOutput).GetResolve)
		if err != nil {
			return nil, err
		}
		return unwrapResolve(raw)
	case opValidate:
		return invokeUnaryRow(row, key, func() (*pb.ValidateOutput, error) {
			return client.Validate(ctx, &pb.ValidateInput{Validate: payload, HeaderJson: hdr})
		}, (*pb.ValidateOutput).GetErrorJson, (*pb.ValidateOutput).GetValidate)
	case opMigrate:
		return invokeUnaryRow(row, key, func() (*pb.MigrateOutput, error) {
			return client.Migrate(ctx, &pb.MigrateInput{Migrate: payload, HeaderJson: hdr})
		}, (*pb.MigrateOutput).GetErrorJson, (*pb.MigrateOutput).GetMigrate)
	case opBuild:
		return invokeUnaryRow(row, key, func() (*pb.BuildOutput, error) {
			return client.Build(ctx, &pb.BuildInput{Build: payload, HeaderJson: hdr})
		}, (*pb.BuildOutput).GetErrorJson, (*pb.BuildOutput).GetBuild)
	case opCheck:
		return invokeUnaryRow(row, key, func() (*pb.CheckOutput, error) {
			return client.Check(ctx, &pb.CheckInput{Check: payload, HeaderJson: hdr})
		}, (*pb.CheckOutput).GetErrorJson, (*pb.CheckOutput).GetCheck)
	case "call":
		return invokeUnaryRow(row, key, func() (*pb.CallOutput, error) { return client.Call(ctx, &pb.CallInput{Call: payload, HeaderJson: hdr}) }, (*pb.CallOutput).GetErrorJson, (*pb.CallOutput).GetCall)
	case "transition":
		return invokeUnaryRow(row, key, func() (*pb.TransitionOutput, error) {
			return client.Transition(ctx, &pb.TransitionInput{Transition: payload, HeaderJson: hdr})
		}, (*pb.TransitionOutput).GetErrorJson, (*pb.TransitionOutput).GetTransition)
	case "status":
		return invokeUnaryRow(row, key, func() (*pb.StatusOutput, error) {
			return client.Status(ctx, &pb.StatusInput{Status: payload, HeaderJson: hdr})
		}, (*pb.StatusOutput).GetErrorJson, (*pb.StatusOutput).GetStatus)
	case "admit":
		return invokeUnaryRow(row, key, func() (*pb.AdmitOutput, error) {
			return client.Admit(ctx, &pb.AdmitInput{Admit: payload, HeaderJson: hdr})
		}, (*pb.AdmitOutput).GetErrorJson, (*pb.AdmitOutput).GetAdmit)
	case "activate":
		return invokeUnaryRow(row, key, func() (*pb.ActivateOutput, error) {
			return client.Activate(ctx, &pb.ActivateInput{Activate: payload, HeaderJson: hdr})
		}, (*pb.ActivateOutput).GetErrorJson, (*pb.ActivateOutput).GetActivate)
	case "venue":
		return invokeUnaryRow(row, key, func() (*pb.VenueOutput, error) {
			return client.Venue(ctx, &pb.VenueInput{Venue: payload, HeaderJson: hdr})
		}, (*pb.VenueOutput).GetErrorJson, (*pb.VenueOutput).GetVenue)
	case "grant":
		return invokeUnaryRow(row, key, func() (*pb.GrantOutput, error) {
			return client.Grant(ctx, &pb.GrantInput{Grant: payload, HeaderJson: hdr})
		}, (*pb.GrantOutput).GetErrorJson, (*pb.GrantOutput).GetGrant)
	case "bind":
		return invokeUnaryRow(row, key, func() (*pb.BindOutput, error) { return client.Bind(ctx, &pb.BindInput{Bind: payload, HeaderJson: hdr}) }, (*pb.BindOutput).GetErrorJson, (*pb.BindOutput).GetBind)
	case "unbind":
		return invokeUnaryRow(row, key, func() (*pb.UnbindOutput, error) {
			return client.Unbind(ctx, &pb.UnbindInput{Unbind: payload, HeaderJson: hdr})
		}, (*pb.UnbindOutput).GetErrorJson, (*pb.UnbindOutput).GetUnbind)
	case opRun:
		return runTerminalRow(ctx, client, key, hdr, payload)
	}
	return nil, fmt.Errorf("charly %s: row %q is not a method-table row", key, row)
}
