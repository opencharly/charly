package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// opCopy and opConsole are the rows of a driver that copy files to and from the deployment it drives, and attach a
// terminal to its console (D-VENUE-1, D-VENUE-5, D-VENUE-6).
const (
	opCopy    = "copy"
	opConsole = "console"
)

// hostCopyRow answers a plugin's request for the driver method `copy` (D-ROLE-7, D-VENUE-1, D-VENUE-6): core checks
// the #CopyRequest against its definition, permits it by the rule of its row, derives #CopyInput from the load, calls
// the driver the load selects and relays the archive on the call's terminal stream (D-PROTO-10): chunks of stdin to
// the driver for an `into`, chunks of stdout back for a `from`.
func hostCopyRow(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
	if err := hostsvc.CheckCallerRequest(opCopy, payload); err != nil {
		return err
	}
	var req spec.CopyRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return callerror.Errorf("invalid", "callerRequest.%s: %s", opCopy, err)
	}
	call, err := authorizeHostRow(ctx, opCopy, key, headerJSON, payload)
	if err != nil {
		return err
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, in, err := deploymentDriver(ctx, opCopy, call, req.Identity)
	if err != nil {
		return err
	}
	body, err := json.Marshal(spec.CopyInput{Identity: in.Identity, Body: in.Body, Reference: in.Reference, Into: req.Into, From: req.From})
	if err != nil {
		return err
	}
	return callDriverCopy(ctx, driver, req.Identity, body, req.Into != "", term)
}

// hostConsoleRow answers a plugin's request for the driver method `console` (D-ROLE-7, D-VENUE-5, D-VENUE-6): the
// driver gets the node's #NodeInput and both sides stream terminal frames until the caller ends its call, and the
// deployment runs on.
func hostConsoleRow(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
	if err := hostsvc.CheckCallerRequest(opConsole, payload); err != nil {
		return err
	}
	var req spec.NodeRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return callerror.Errorf("invalid", "callerRequest.%s: %s", opConsole, err)
	}
	call, err := authorizeHostRow(ctx, opConsole, key, headerJSON, payload)
	if err != nil {
		return err
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, in, err := deploymentDriver(ctx, opConsole, call, req.Identity)
	if err != nil {
		return err
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return callDriverConsole(ctx, driver, req.Identity, body, term)
}

// deploymentDriver is the driver a request for row about the deployment identity of the call's project goes to
// (D-DRV-1), and the #NodeInput core derives for it (D-ROLE-7). The row is refused while nodes are resolved or
// validated (D-ROLE-8), for a node that is no deployment, for a driver that does not serve the row (D-ROLE-1), and
// for a venue that does not declare the row's access (D-VENUE-2, D-VENUE-5).
func deploymentDriver(ctx context.Context, row string, call hostCoreCall, identity spec.Ref) (provider, spec.NodeInput, error) {
	if whileResolving(call.Context) {
		return provider{}, spec.NodeInput{}, callerror.Errorf("unmet", "%s: a node is being resolved, and the venue is reached after that", row)
	}
	if len(loadsInValidation(call.Context)) > 0 {
		return provider{}, spec.NodeInput{}, callerror.Errorf("unmet", "%s: nothing runs in a venue while nodes are validated (D-ROLE-8)", row)
	}
	load, n := call.found.load, call.found.n
	if !n.deployment() {
		return provider{}, spec.NodeInput{}, callerror.Errorf("denied", "%s: %q is of kind %s, which is no deployment kind (D-ROLE-7)", row, identity, n.word())
	}
	in, err := load.nodeInput(ctx, n)
	if err != nil {
		return provider{}, spec.NodeInput{}, fmt.Errorf("%s: %s: %w", row, identity, err)
	}
	driver, err := driverOf(ctx, n.subsystem())
	if err != nil {
		return provider{}, spec.NodeInput{}, err
	}
	if !driver.serves(row) {
		return provider{}, spec.NodeInput{}, callerror.Errorf("unmet", "%s of %q: the driver %s serves no such method (D-ROLE-1)", row, identity, driver.key)
	}
	if err := venueAllows(ctx, driver, row, identity, in); err != nil {
		return provider{}, spec.NodeInput{}, err
	}
	return driver, in, nil
}

// venueAllows refuses a row the venue the driver resolves for the node does not declare (D-VENUE-2, D-VENUE-5). The
// driver's `venue` row gives the resolved venue output, whose `access` list says what its venue serves; the refusal
// names the venue.
func venueAllows(ctx context.Context, driver provider, row string, identity spec.Ref, in spec.NodeInput) error {
	what := row + " of " + string(identity)
	if !driver.serves(opVenue) {
		return callerror.Errorf("unmet", "%s: the driver %s serves no venue row, which declares the accesses of its venue (D-VENUE-2)", what, driver.key)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	reply, err := callProvider(ctx, driver, opVenue, identity, payload)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	var venue spec.VenueOutput
	if err := json.Unmarshal(reply, &venue); err != nil {
		return callerror.Errorf("invalid", "venue of %q: %s", identity, err)
	}
	arm, accesses, err := venueAccess(venue)
	if err != nil {
		return callerror.Errorf("invalid", "venue of %q: %s", identity, err)
	}
	if !slices.Contains(accesses, row) {
		return callerror.Errorf("denied", "%s: the venue %s does not serve %s; it serves %s (D-VENUE-2)", what, arm, row, strings.Join(accesses, ", "))
	}
	return nil
}

// venueAccess is the venue and the accesses a resolved venue output declares (#VenueOutput, D-VENUE-2): one arm, and
// its `access` list.
func venueAccess(venue spec.VenueOutput) (string, []string, error) {
	var arms []string
	for key := range venue {
		if key != "access" && key != "via" && key != "display" {
			arms = append(arms, key)
		}
	}
	slices.Sort(arms)
	if len(arms) != 1 {
		return "", nil, fmt.Errorf("a venue output carries one venue, and it carries %v", arms)
	}
	raw, ok := venue["access"]
	if !ok {
		return "", nil, fmt.Errorf("the venue %s declares no access list", arms[0])
	}
	list, ok := raw.([]any)
	if !ok {
		return "", nil, fmt.Errorf("the venue %s: access is %T, not a list", arms[0], raw)
	}
	accesses := make([]string, 0, len(list))
	for _, item := range list {
		word, ok := item.(string)
		if !ok {
			return "", nil, fmt.Errorf("the venue %s: access entry %v is %T, not a word", arms[0], item, item)
		}
		accesses = append(accesses, word)
	}
	return arms[0], accesses, nil
}

// driverTerminal is the client side of a terminal row core calls on a driver (`copy`, `console`).
type driverTerminal interface {
	Send(*pb.TerminalFrame) error
	CloseSend() error
	Recv() (*pb.TerminalFrame, error)
}

// openTerminalRow starts the terminal row on the driver with the input core derives: the first frame carries it, the
// call header and its id (D-PROTO-10). The returned end releases the call's record and cancels what is left of it.
func openTerminalRow(ctx context.Context, prov provider, row string, identity spec.Ref, input []byte) (driverTerminal, func(), error) {
	what := row + " " + string(prov.key) + " of plugin " + prov.plugin
	if err := hostsvc.CheckInput(row, input); err != nil {
		return nil, nil, fmt.Errorf("%s: its request: %w", what, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	deadline, bounded := ctx.Deadline()
	if !bounded {
		deadline = time.Now().Add(openDeadline)
	}
	header, err := callHeader(prov.key, deadline)
	if err != nil {
		return nil, nil, fmt.Errorf("call header of %s: %w", prov.key, err)
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	recordCoreCall(string(header.CallID), hostCoreCall{
		Key: string(prov.key), Method: row, Identity: string(identity), Context: ctx,
	})
	end := func() {
		forgetCoreCall(string(header.CallID))
		cancel()
	}
	var stream driverTerminal
	switch row {
	case opCopy:
		stream, err = prov.client.Copy(prov.callContext(ctx, identity))
	case opConsole:
		stream, err = prov.client.Console(prov.callContext(ctx, identity))
	default:
		err = callerror.Errorf("unmet", "%s: it is no terminal row", row)
	}
	if err != nil {
		end()
		return nil, nil, rowError(what, err)
	}
	if err := stream.Send(&pb.TerminalFrame{InputJson: input, HeaderJson: raw, CallId: string(header.CallID)}); err != nil {
		end()
		return nil, nil, rowError(what, err)
	}
	return stream, end, nil
}

// callDriverCopy relays a copy on the call's terminal stream (D-PROTO-10, D-VENUE-6): for an `into`, the chunks of
// stdin the caller sends go to the driver up to the end of its messages, which ends the archive on the driver's side;
// for a `from`, the caller sends no more, and the chunks of stdout the driver sends back are the archive. The end of
// the driver's call is the end of the row (D-PROTO-1).
func callDriverCopy(ctx context.Context, driver provider, identity spec.Ref, input []byte, into bool, term *hostsvc.Terminal) error {
	what := opCopy + " " + string(driver.key) + " of plugin " + driver.plugin
	stream, end, err := openTerminalRow(ctx, driver, opCopy, identity, input)
	if err != nil {
		return err
	}
	defer end()
	if into {
		for {
			arm, err := term.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if err := hostsvc.CheckStream(arm); err != nil {
				return fmt.Errorf("%s: its stream: %w", what, err)
			}
			if err := stream.Send(&pb.TerminalFrame{StreamJson: arm}); err != nil {
				return rowError(what, err)
			}
		}
	}
	if err := stream.CloseSend(); err != nil {
		return rowError(what, err)
	}
	return relayDriverTerminal(stream, what, term.Send)
}

// callDriverConsole relays a console on the call's terminal stream both ways (D-PROTO-10, D-VENUE-6): what the caller
// sends goes to the driver, and what the driver sends goes back. The caller leaves by ending its call, and the
// deployment runs on: what ends the call reaches the driver as the same.
func callDriverConsole(ctx context.Context, driver provider, identity spec.Ref, input []byte, term *hostsvc.Terminal) error {
	what := opConsole + " " + string(driver.key) + " of plugin " + driver.plugin
	stream, end, err := openTerminalRow(ctx, driver, opConsole, identity, input)
	if err != nil {
		return err
	}
	defer end()
	up := make(chan error, 1)
	go func() {
		for {
			arm, err := term.Next()
			if errors.Is(err, io.EOF) {
				up <- stream.CloseSend()
				return
			}
			if err != nil {
				up <- err
				return
			}
			if err := hostsvc.CheckStream(arm); err != nil {
				up <- fmt.Errorf("%s: its stream: %w", what, err)
				return
			}
			if err := stream.Send(&pb.TerminalFrame{StreamJson: arm}); err != nil {
				up <- rowError(what, err)
				return
			}
		}
	}()
	downErr := relayDriverTerminal(stream, what, term.Send)
	term.Stop()
	upErr := <-up
	if downErr != nil {
		return downErr
	}
	return upErr
}

// relayDriverTerminal passes the driver's #Stream arms on through send until its call ends (D-PROTO-10).
func relayDriverTerminal(stream driverTerminal, what string, send func(arm []byte) error) error {
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return rowError(what, err)
		}
		arm := frame.GetStreamJson()
		if err := hostsvc.CheckStream(arm); err != nil {
			return fmt.Errorf("%s: its stream: %w", what, err)
		}
		if err := send(arm); err != nil {
			return err
		}
	}
}
