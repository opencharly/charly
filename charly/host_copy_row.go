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
// the #CopyRequest against its definition, judges it by D-ROLE-7, derives #CopyInput from the load, calls
// the driver of the deployment and relays the archive on the call's terminal stream (D-PROTO-10): chunks of stdin to
// the driver for an `into`, chunks of stdout back for a `from`.
func hostCopyRow(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
	call, err := authorizeHostRow(ctx, opCopy, key, headerJSON, payload)
	if err != nil {
		return err
	}
	var req spec.CopyRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return callerror.Errorf("invalid", "callerRequest.%s: %s", opCopy, err)
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, in, err := servingDriver(ctx, opCopy, call, req.Identity)
	if err != nil {
		return err
	}
	body, err := json.Marshal(spec.CopyInput{Identity: in.Identity, Body: in.Body, Reference: in.Reference, Into: req.Into, From: req.From})
	if err != nil {
		return err
	}
	return callDriverCopy(ctx, driver, in.Identity, body, req.Into != "", term)
}

// hostConsoleRow answers a plugin's request for the driver method `console` (D-ROLE-7, D-VENUE-5, D-VENUE-6): the
// driver gets the node's #NodeInput and both sides stream terminal frames until the caller ends its call, and the
// deployment runs on.
func hostConsoleRow(ctx context.Context, key string, payload, headerJSON []byte, term *hostsvc.Terminal) error {
	call, err := authorizeHostRow(ctx, opConsole, key, headerJSON, payload)
	if err != nil {
		return err
	}
	var req spec.NodeRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return callerror.Errorf("invalid", "callerRequest.%s: %s", opConsole, err)
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, in, err := servingDriver(ctx, opConsole, call, req.Identity)
	if err != nil {
		return err
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return callDriverConsole(ctx, driver, in.Identity, body, term)
}

// servingDriver is the driver that serves row for the deployment identity (D-DRV-1), and the #NodeInput core derives for
// it (D-ROLE-7): those of the deployment whose venue it has (D-VENUE-2). The row is refused for a driver that does not serve it (D-ROLE-1), and for a venue that does not declare
// the row's access (D-VENUE-2, D-VENUE-5).
func servingDriver(ctx context.Context, row string, call hostCoreCall, identity spec.Ref) (provider, spec.NodeInput, error) {
	if err := reachable(call, row, identity); err != nil {
		return provider{}, spec.NodeInput{}, err
	}
	load := call.found.load
	n, err := load.entered(call.found.n)
	if err != nil {
		return provider{}, spec.NodeInput{}, fmt.Errorf("%s: %w", row, err)
	}
	driver, in, err := call.driven(ctx, load, n)
	if err != nil {
		return provider{}, spec.NodeInput{}, fmt.Errorf("%s: %s: %w", row, identity, err)
	}
	if !driver.serves(row) {
		return provider{}, spec.NodeInput{}, callerror.Errorf("unmet", "%s of %q: the driver %s serves no such method (D-ROLE-1)", row, identity, driver.key)
	}
	_, err = call.venueAt(ctx, load, n, row)
	return driver, in, err
}

// reachable refuses a row about the deployment that the call names while nodes are resolved or validated (D-ROLE-8), and
// for a node that is no deployment.
func reachable(call hostCoreCall, row string, identity spec.Ref) error {
	if whileResolving(call.Context) {
		return callerror.Errorf("unmet", "%s: a node is being resolved, and the venue is reached after that", row)
	}
	if len(loadsInValidation(call.Context)) > 0 {
		return callerror.Errorf("unmet", "%s: nothing runs in a venue while nodes are validated (D-ROLE-8)", row)
	}
	return call.found.n.isDeployment(row, identity)
}

// driven is the driver of the deployment n of load (D-DRV-1), and the #NodeInput core derives for it.
func (c hostCoreCall) driven(ctx context.Context, load *loadedProject, n *linkedNode) (provider, spec.NodeInput, error) {
	in, err := c.deployedInput(ctx, load, n)
	if err != nil {
		return provider{}, spec.NodeInput{}, err
	}
	records, subsystem := load.drivenBy(n)
	driver, err := deploymentDriver(ctx, subsystem, records)
	return driver, in, err
}

// entered is the deployment whose venue n has: n itself, or for an inner node that applies to the deployment around it,
// that one (D-NEST-6, D-VENUE-2).
func (p *loadedProject) entered(n *linkedNode) (*linkedNode, error) {
	for n.Project.kinds.Kinds[n.Kind].Applies {
		around, _, err := p.runsIn(n)
		if around == nil {
			return n, err
		}
		n = around
	}
	return n, nil
}

// venueAt is the venue of the deployment n of load for row, with the way to it in `via`: the venue of the deployment around it,
// at every depth (D-NEST-5, D-VENUE-5).
func (c hostCoreCall) venueAt(ctx context.Context, load *loadedProject, n *linkedNode, row string) (spec.VenueOutput, error) {
	n, err := load.entered(n)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", row, err)
	}
	driver, in, err := c.driven(ctx, load, n)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", row, load.refs[n], err)
	}
	venue, err := venueOf(ctx, driver, row, in.Identity, in)
	if err != nil || venue["via"] != nil {
		return venue, err
	}
	around, _, err := load.runsIn(n)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", row, err)
	}
	via, err := c.venueInside(ctx, load, around)
	if via != nil {
		venue["via"] = map[string]any(via)
	}
	return venue, err
}

// venueInside is the venue of what runs inside the deployment around, which has to serve `exec`: it is realized in it and
// reached through it (D-NEST-5). It is nil on the host.
func (c hostCoreCall) venueInside(ctx context.Context, load *loadedProject, around *linkedNode) (spec.VenueOutput, error) {
	if around == nil {
		return nil, nil
	}
	return c.venueAt(ctx, load, around, opExec)
}

// venueOf is the venue the driver resolves for the node (D-VENUE-5). A row that its `access` list lacks is refused, and
// the refusal names the venue (D-VENUE-2).
func venueOf(ctx context.Context, driver provider, row string, identity spec.Ref, in spec.NodeInput) (spec.VenueOutput, error) {
	what := row + " of " + string(identity)
	if !driver.serves(opVenue) {
		return nil, callerror.Errorf("unmet", "%s: the driver %s serves no venue row, which declares the accesses of its venue (D-VENUE-2)", what, driver.key)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	reply, err := callProvider(ctx, driver, opVenue, identity, payload)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	var venue spec.VenueOutput
	if err := json.Unmarshal(reply, &venue); err != nil {
		return nil, callerror.Errorf("invalid", "venue of %q: %s", identity, err)
	}
	arm, accesses := venueAccess(venue)
	if !slices.Contains(accesses, row) {
		return nil, callerror.Errorf("invalid", "%s: the venue %s does not serve %s; it serves %s (D-VENUE-2)", what, arm, row, strings.Join(accesses, ", "))
	}
	return venue, nil
}

// venueAccess is the venue and the accesses a resolved venue output declares (#VenueOutput, D-VENUE-2). The call
// already held the driver's answer to #VenueOutput (D-PROTO-6), so it carries one arm and the list of words.
func venueAccess(venue spec.VenueOutput) (string, []string) {
	var arm string
	for key := range venue {
		if key != "access" && key != "via" && key != "display" {
			arm = key
		}
	}
	list := venue["access"].([]any)
	accesses := make([]string, 0, len(list))
	for _, item := range list {
		accesses = append(accesses, item.(string))
	}
	return arm, accesses
}

// driverTerminal is the client side of a terminal row core calls on a driver (`copy`, `console`).
type driverTerminal interface {
	Send(*pb.TerminalFrame) error
	CloseSend() error
	Recv() (*pb.TerminalFrame, error)
}

// openTerminalRow starts the terminal row on the driver with the input core derives: the first frame carries it, the
// call header and its id (D-PROTO-10). open is the driver's client call of the row. The returned end releases the
// call's record and cancels what is left of it.
func openTerminalRow(ctx context.Context, prov provider, row string, identity spec.Ref, input []byte, open func(context.Context) (driverTerminal, error)) (driverTerminal, func(), error) {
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
	header, err := callHeader(ctx, prov.key, deadline)
	if err != nil {
		return nil, nil, fmt.Errorf("call header of %s: %w", prov.key, err)
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	recordCoreCall(string(header.CallID), hostCoreCall{
		Key: string(prov.key), Identity: string(identity), Context: ctx,
	})
	end := func() {
		forgetCoreCall(string(header.CallID))
		cancel()
	}
	stream, err := open(prov.callContext(ctx, identity))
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
	stream, end, err := openTerminalRow(ctx, driver, opCopy, identity, input, func(c context.Context) (driverTerminal, error) {
		return driver.client.Copy(c)
	})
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, end, err := openTerminalRow(ctx, driver, opConsole, identity, input, func(c context.Context) (driverTerminal, error) {
		return driver.client.Console(c)
	})
	if err != nil {
		return err
	}
	defer end()
	up := make(chan error, 1)
	// A frame the caller may not send ends the driver's call too: the cancel ends its stream, so the relay below
	// does not wait for an input that never comes.
	fail := func(err error) {
		cancel()
		up <- err
	}
	go func() {
		for {
			arm, err := term.Next()
			if errors.Is(err, io.EOF) {
				up <- stream.CloseSend()
				return
			}
			if err != nil {
				fail(rowError(what, err))
				return
			}
			if err := hostsvc.CheckStream(arm); err != nil {
				fail(fmt.Errorf("%s: its stream: %w", what, err))
				return
			}
			if err := stream.Send(&pb.TerminalFrame{StreamJson: arm}); err != nil {
				fail(rowError(what, err))
				return
			}
		}
	}()
	downErr := relayDriverTerminal(stream, what, term.Send)
	term.Stop()
	upErr := <-up
	if upErr != nil {
		return upErr
	}
	return downErr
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
