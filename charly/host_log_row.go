package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// opLog is the row of a driver that streams the log output of the deployment it drives (D-PROTO-10).
const opLog = "log"

// hostLogRow answers a plugin's request for the driver method `log` (D-ROLE-7): core checks the #LogRequest against
// its definition, permits it by the rule of its row, derives #LogInput from the load, calls the driver the load
// selects and hands each #Stream arm on through send. Its answer is the row's output, #Done.
func hostLogRow(ctx context.Context, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error) {
	if err := hostsvc.CheckCallerRequest(opLog, payload); err != nil {
		return nil, err
	}
	var req spec.LogRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, callerror.Errorf("invalid", "callerRequest.%s: %s", opLog, err)
	}
	call, err := authorizeHostRow(ctx, opLog, key, headerJSON, payload)
	if err != nil {
		return nil, err
	}
	if role, _, _ := strings.Cut(key, ":"); role != string(ClassKind) {
		return nil, callerror.Errorf("denied", "%s %s: the request names the kind of the node, never its driver (D-ROLE-7)", opLog, key)
	}
	project, err := projectOfCall(opLog)
	if err != nil {
		return nil, err
	}
	n := project.named[req.Identity]
	if n == nil {
		return nil, callerror.Errorf("denied", "%s: %q is no node of the project of the call (D-ROLE-7)", opLog, req.Identity)
	}
	if !n.deployment() {
		return nil, callerror.Errorf("denied", "%s: %q is of kind %s, which is no deployment kind (D-ROLE-7)", opLog, req.Identity, n.word())
	}
	in, err := logInput(ctx, project, n, req.Follow)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", opLog, req.Identity, err)
	}
	// A deployment kind has the subsystem of its word (DESIGN's M3); the local document selects the driver (D-DRV-1).
	driver, err := driverOf(ctx, string(n.word()))
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	return callLogStream(ctx, driver, req.Identity, in, send)
}

// logInput is the driver's #LogInput for the node: its identity, its body, the resolved value of each reference
// (D-DEF-3; DESIGN §11.1, Link), and whether the stream follows the log.
func logInput(ctx context.Context, p *loadedProject, n *linkedNode, follow bool) (spec.LogInput, error) {
	body, err := n.body()
	if err != nil {
		return spec.LogInput{}, err
	}
	in := spec.LogInput{Identity: p.refs[n], Body: body.Value, Reference: map[string]spec.Resolved{}, Follow: follow}
	for _, ref := range n.Refs {
		resolved, err := p.resolveNode(ctx, ref.To)
		if err != nil {
			return spec.LogInput{}, err
		}
		in.Reference[ref.Name] = resolved
	}
	return in, nil
}

// callLogStream calls the `log` row of the driver prov with the header of a call core makes, and relays each #Stream
// arm through send as it arrives. What it answers is the row's output, which the driver sends in the call's last frame
// (D-PROTO-1, D-PROTO-10).
func callLogStream(ctx context.Context, prov provider, identity spec.Ref, in spec.LogInput, send func(arm []byte) error) ([]byte, error) {
	what := opLog + " " + string(prov.key) + " of plugin " + prov.plugin
	if !prov.serves(opLog) {
		return nil, callerror.Errorf("unmet", "%s: the plugin serves no such method", what)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	if err := hostsvc.CheckInput(opLog, payload); err != nil {
		return nil, fmt.Errorf("%s: its request: %w", what, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, bounded := ctx.Deadline()
	if !bounded {
		deadline = time.Now().Add(openDeadline)
	}
	header, err := callHeader(prov.key, deadline)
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
		Key: string(prov.key), Method: opLog, Project: currentProjectDigest(), Identity: string(identity), Context: ctx,
	})
	defer forgetCoreCall(string(header.CallID))
	stream, err := prov.client.Log(prov.callContext(ctx, identity), &pb.LogInput{Log: payload, HeaderJson: raw})
	if err != nil {
		return nil, rowError(what, err)
	}
	reply, err := transport.StreamReply(stream, func(arm []byte) error {
		if err := hostsvc.CheckStream(arm); err != nil {
			return fmt.Errorf("%s: its stream: %w", what, err)
		}
		return send(arm)
	})
	if err != nil {
		return nil, rowError(what, err)
	}
	if err := hostsvc.CheckOutput(opLog, reply); err != nil {
		return nil, fmt.Errorf("%s: its answer: %w", what, err)
	}
	return reply, nil
}

// rowError is what core answers for err of row what: an #Error it made itself as it is, and an error a plugin ended
// its call with as the #Error it carries (D-PROTO-7).
func rowError(what string, err error) error {
	var said *callerror.Error
	if errors.As(err, &said) {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: %w", what, callerror.Received(err, nil))
}
