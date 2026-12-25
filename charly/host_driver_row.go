package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// clusterSubsystem is the subsystem whose driver also drives the pods and vms written inside its nodes (D-DRV-1).
const clusterSubsystem = "kubernetes"

// askDriver answers a plugin's request for a method that only reads a deployment. The driver gets what core derives of
// the node, and nothing the plugin wrote but its identity (D-ROLE-7).
func askDriver(ctx context.Context, call hostCoreCall, row string, payload []byte) ([]byte, error) {
	if whileResolving(call.Context) {
		return nil, callerror.Errorf("unmet", "%s: a node is being resolved, and a deployment is read after that", row)
	}
	var asked spec.NodeRequest
	if err := json.Unmarshal(payload, &asked); err != nil {
		return nil, callerror.Errorf("invalid", "%s: %s", row, err)
	}
	load, n, err := call.node(row, asked.Identity)
	if err != nil {
		return nil, err
	}
	if n == nil || !n.deployment() {
		return nil, callerror.Errorf("unmet", "%s: %q is no deployment", row, asked.Identity)
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, err := driverOf(ctx, n.subsystem())
	if err != nil {
		return nil, fmt.Errorf("%s of %q: %w", row, asked.Identity, err)
	}
	if !driver.serves(row) { // an optional method, which core does not call then (D-ROLE-1)
		return nil, callerror.Errorf("unmet", "%s of %q: the driver %s has no such method", row, asked.Identity, driver.key)
	}
	in, err := load.nodeInput(ctx, n)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", row, err)
	}
	input, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	return callProvider(ctx, driver, row, asked.Identity, input)
}

// subsystem is the one whose driver drives the deployment n.
func (n *linkedNode) subsystem() string {
	if n.Parent != nil && n.Parent.word() == clusterSubsystem {
		return clusterSubsystem
	}
	return string(n.word())
}
