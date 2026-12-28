package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// The methods of the method table core sends by name.
const (
	opResolve    = "resolve"
	opValidate   = "validate"
	opMigrate    = "migrate"
	opBuild      = "build"
	opCheck      = "check"
	opTransition = "transition"
	opRealize    = "realize"
	opCapture    = "capture"
	opRestore    = "restore"
	opStatus     = "status"
	opVenue      = "venue"
	opRun        = "run"
	opCall       = "call"
)

const (
	// callGrace is how long the plugin of a call that is over may take to stop (D-PROTO-8).
	callGrace = 10 * time.Second

	// openDeadline is the deadline of a call whose caller has none.
	openDeadline = 2 * time.Hour
)

// noProjectDigest is the project digest of a call made without a project (D-PLUG-5): the digest of
// no document.
var noProjectDigest = fmt.Sprintf("sha256:%x", sha256.Sum256(nil))

// callHeader is the header of a call core makes, checked against its definition before it is sent (D-PROTO-6,
// D-PROTO-12).
func callHeader(ctx context.Context, key spec.Key, deadline time.Time) (spec.CallHeader, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return spec.CallHeader{}, fmt.Errorf("call id: %w", err)
	}
	h := spec.CallHeader{
		CallID:   spec.CallId(hex.EncodeToString(id[:])),
		Key:      key,
		Project:  spec.Digest(cmp.Or(string(projectOf(ctx).digest), noProjectDigest)),
		Deadline: spec.CallDuration(fmt.Sprintf("%dms", max(time.Until(deadline).Milliseconds(), 0))),
		Grace:    spec.CallDuration(callGrace.String()),
	}
	return h, climodel.ValidateGenerated("#CallHeader", h)
}

// callProvider is a call core makes itself: of a method of a key, about the node identity where it is about one.
// What the plugin asks of core for it is granted while the call lasts, and ends with it.
func callProvider(ctx context.Context, prov provider, method string, identity spec.Ref, payload []byte) ([]byte, error) {
	return callServing(ctx, hostCoreCall{}, prov, method, identity, payload)
}

// callMaking is callProvider for a call that makes the artifact of the key artifact: what its plugin puts into the
// store is that one (D-PROTO-22).
func callMaking(ctx context.Context, prov provider, method string, identity spec.Ref, payload []byte, artifact spec.Digest) ([]byte, error) {
	return callServing(ctx, hostCoreCall{Artifact: artifact}, prov, method, identity, payload)
}

// callServing is callProvider with what the record of the call says beyond the call itself: the call of an api has the
// permission of the call it serves (D-ROLE-7).
func callServing(ctx context.Context, record hostCoreCall, prov provider, method string, identity spec.Ref, payload []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, bounded := ctx.Deadline()
	if !bounded {
		deadline = time.Now().Add(openDeadline)
	}
	header, err := callHeader(ctx, prov.key, deadline)
	if err != nil {
		return nil, fmt.Errorf("call header of %s: %w", prov.key, err)
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	record.Key, record.Method, record.Identity, record.Context, record.Screens = string(prov.key), method, string(identity), ctx, screensOf(payload)
	recordCoreCall(string(header.CallID), record)
	defer forgetCoreCall(string(header.CallID))
	return callProviderRow(ctx, prov, method, payload, raw)
}

// callProviderStream is callProvider for a streaming row — `realize`, `capture` and `restore`: each arm of the
// driver's #Stream goes to send as it comes (D-PROTO-10).
func callProviderStream(ctx context.Context, prov provider, method string, identity spec.Ref, payload []byte, send func(arm []byte) error) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, bounded := ctx.Deadline()
	if !bounded {
		deadline = time.Now().Add(openDeadline)
	}
	header, err := callHeader(ctx, prov.key, deadline)
	if err != nil {
		return nil, fmt.Errorf("call header of %s: %w", prov.key, err)
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	recordCoreCall(string(header.CallID), hostCoreCall{
		Key: string(prov.key), Method: method, Identity: string(identity), Context: ctx, Screens: screensOf(payload),
	})
	defer forgetCoreCall(string(header.CallID))
	return callProviderRowSend(ctx, prov, method, payload, raw, send)
}

// streamReceiver is a server-streaming row's client side.
type streamReceiver interface {
	Recv() (*pb.StreamFrame, error)
}

// invokeRowStream sends one server-streaming row to the Charly service: each arm of the stream is held to #Stream
// (D-PROTO-6) and handed to send, and the last frame's output is the answer (D-PROTO-10).
func invokeRowStream(ctx context.Context, client pb.CharlyClient, row string, payload, hdr []byte, send func(arm []byte) error) (json.RawMessage, error) {
	var (
		stream streamReceiver
		err    error
	)
	switch row {
	case opRealize:
		stream, err = client.Realize(ctx, &pb.RealizeInput{Realize: payload, HeaderJson: hdr})
	case opCapture:
		stream, err = client.Capture(ctx, &pb.CaptureInput{Capture: payload, HeaderJson: hdr})
	case opRestore:
		stream, err = client.Restore(ctx, &pb.RestoreInput{Restore: payload, HeaderJson: hdr})
	default:
		return nil, errors.New("it is no streaming method core sends")
	}
	if err != nil {
		return nil, err
	}
	reply, err := transport.StreamReply(stream, func(arm []byte) error {
		if err := hostsvc.CheckStream(arm); err != nil {
			return fmt.Errorf("its stream: %w", err)
		}
		if send != nil {
			return send(arm)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(reply), nil
}

// invokeUnaryRow sends one unary row to the Charly service, converting a transport error or the
// reply's #Error into an error and returning the reply's inner bytes.
func invokeUnaryRow[Out any](call func() (*Out, error), errJSON func(*Out) []byte, value func(*Out) []byte) (json.RawMessage, error) {
	out, err := call()
	if err := callerror.Received(err, errJSON(out)); err != nil {
		return nil, err
	}
	return json.RawMessage(value(out)), nil
}

// invokeRowRaw sends one named row to the Charly service with the given header and returns the
// row's payload JSON (the reply's inner bytes), or the #Error it carries (D-PROTO-7).
func invokeRowRaw(ctx context.Context, client pb.CharlyClient, row string, payload, hdr []byte) (json.RawMessage, error) {
	switch row {
	case opResolve:
		return invokeUnaryRow(func() (*pb.ResolveOutput, error) {
			return client.Resolve(ctx, &pb.ResolveInput{Resolve: payload, HeaderJson: hdr})
		}, (*pb.ResolveOutput).GetErrorJson, (*pb.ResolveOutput).GetResolve)
	case opValidate:
		return invokeUnaryRow(func() (*pb.ValidateOutput, error) {
			return client.Validate(ctx, &pb.ValidateInput{Validate: payload, HeaderJson: hdr})
		}, (*pb.ValidateOutput).GetErrorJson, (*pb.ValidateOutput).GetValidate)
	case opMigrate:
		return invokeUnaryRow(func() (*pb.MigrateOutput, error) {
			return client.Migrate(ctx, &pb.MigrateInput{Migrate: payload, HeaderJson: hdr})
		}, (*pb.MigrateOutput).GetErrorJson, (*pb.MigrateOutput).GetMigrate)
	case opBuild:
		return invokeUnaryRow(func() (*pb.BuildOutput, error) {
			return client.Build(ctx, &pb.BuildInput{Build: payload, HeaderJson: hdr})
		}, (*pb.BuildOutput).GetErrorJson, (*pb.BuildOutput).GetBuild)
	case opCheck:
		return invokeUnaryRow(func() (*pb.CheckOutput, error) {
			return client.Check(ctx, &pb.CheckInput{Check: payload, HeaderJson: hdr})
		}, (*pb.CheckOutput).GetErrorJson, (*pb.CheckOutput).GetCheck)
	case opCall:
		return invokeUnaryRow(func() (*pb.CallOutput, error) { return client.Call(ctx, &pb.CallInput{Call: payload, HeaderJson: hdr}) }, (*pb.CallOutput).GetErrorJson, (*pb.CallOutput).GetCall)
	case opTransition:
		return invokeUnaryRow(func() (*pb.TransitionOutput, error) {
			return client.Transition(ctx, &pb.TransitionInput{Transition: payload, HeaderJson: hdr})
		}, (*pb.TransitionOutput).GetErrorJson, (*pb.TransitionOutput).GetTransition)
	case opStatus:
		return invokeUnaryRow(func() (*pb.StatusOutput, error) {
			return client.Status(ctx, &pb.StatusInput{Status: payload, HeaderJson: hdr})
		}, (*pb.StatusOutput).GetErrorJson, (*pb.StatusOutput).GetStatus)
	case "read":
		return invokeUnaryRow(func() (*pb.ReadOutput, error) {
			return client.Read(ctx, &pb.ReadInput{Read: payload, HeaderJson: hdr})
		}, (*pb.ReadOutput).GetErrorJson, (*pb.ReadOutput).GetRead)
	case "write":
		return invokeUnaryRow(func() (*pb.WriteOutput, error) {
			return client.Write(ctx, &pb.WriteInput{Write: payload, HeaderJson: hdr})
		}, (*pb.WriteOutput).GetErrorJson, (*pb.WriteOutput).GetWrite)
	case "enumerate":
		return invokeUnaryRow(func() (*pb.EnumerateOutput, error) {
			return client.Enumerate(ctx, &pb.EnumerateInput{Enumerate: payload, HeaderJson: hdr})
		}, (*pb.EnumerateOutput).GetErrorJson, (*pb.EnumerateOutput).GetEnumerate)
	case "erase":
		return invokeUnaryRow(func() (*pb.EraseOutput, error) {
			return client.Erase(ctx, &pb.EraseInput{Erase: payload, HeaderJson: hdr})
		}, (*pb.EraseOutput).GetErrorJson, (*pb.EraseOutput).GetErase)
	case "admit":
		return invokeUnaryRow(func() (*pb.AdmitOutput, error) {
			return client.Admit(ctx, &pb.AdmitInput{Admit: payload, HeaderJson: hdr})
		}, (*pb.AdmitOutput).GetErrorJson, (*pb.AdmitOutput).GetAdmit)
	case "activate":
		return invokeUnaryRow(func() (*pb.ActivateOutput, error) {
			return client.Activate(ctx, &pb.ActivateInput{Activate: payload, HeaderJson: hdr})
		}, (*pb.ActivateOutput).GetErrorJson, (*pb.ActivateOutput).GetActivate)
	case "venue":
		return invokeUnaryRow(func() (*pb.VenueOutput, error) {
			return client.Venue(ctx, &pb.VenueInput{Venue: payload, HeaderJson: hdr})
		}, (*pb.VenueOutput).GetErrorJson, (*pb.VenueOutput).GetVenue)
	case "grant":
		return invokeUnaryRow(func() (*pb.GrantOutput, error) {
			return client.Grant(ctx, &pb.GrantInput{Grant: payload, HeaderJson: hdr})
		}, (*pb.GrantOutput).GetErrorJson, (*pb.GrantOutput).GetGrant)
	case "bind":
		return invokeUnaryRow(func() (*pb.BindOutput, error) { return client.Bind(ctx, &pb.BindInput{Bind: payload, HeaderJson: hdr}) }, (*pb.BindOutput).GetErrorJson, (*pb.BindOutput).GetBind)
	case "unbind":
		return invokeUnaryRow(func() (*pb.UnbindOutput, error) {
			return client.Unbind(ctx, &pb.UnbindInput{Unbind: payload, HeaderJson: hdr})
		}, (*pb.UnbindOutput).GetErrorJson, (*pb.UnbindOutput).GetUnbind)
	case opRun:
		return nil, runTerminalRow(ctx, client, hdr, payload, terminalOf(ctx))
	}
	return nil, errors.New("it is no method core sends")
}
