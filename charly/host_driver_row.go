package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// askDriver answers a plugin's request for a method that only reads a deployment. The driver gets what core derives of
// the node, and nothing the plugin wrote but its identity (D-ROLE-7). The node is the one startsMethod looked up for
// the request.
func askDriver(ctx context.Context, call hostCoreCall, row string) ([]byte, error) {
	if whileResolving(call.Context) {
		return nil, callerror.Errorf("unmet", "%s: a node is being resolved, and a deployment is read after that", row)
	}
	if len(loadsInValidation(call.Context)) > 0 {
		return nil, callerror.Errorf("unmet", "%s: no deployment is read while nodes are validated (D-ROLE-8)", row)
	}
	asked, load, n := call.found.ref, call.found.load, call.found.n
	ctx, end := call.within(ctx)
	defer end()
	return call.readDeployment(ctx, load, n, row, asked)
}

// readDeployment asks the driver of the deployment n of load for the method row, which only reads it.
func (c hostCoreCall) readDeployment(ctx context.Context, load *loadedProject, n *linkedNode, row string, identity spec.Ref) ([]byte, error) {
	driver, err := driverOf(ctx, n.subsystem())
	if err != nil {
		return nil, fmt.Errorf("%s of %q: %w", row, identity, err)
	}
	if !driver.serves(row) { // an optional method, which core does not call then (D-ROLE-1)
		return nil, callerror.Errorf("unmet", "%s of %q: the driver %s has no such method", row, identity, driver.key)
	}
	in, err := c.deployedInput(ctx, load, n)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", row, err)
	}
	input, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	return callProvider(ctx, driver, row, identity, input)
}
