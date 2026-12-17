package main

import (
	"encoding/json"

	"github.com/opencharly/spec/container"
	"github.com/opencharly/spec/ops"
	"github.com/opencharly/spec/spec"
)

// engineDescribeFor answers a driver's engine capability from the contract's driver table
// through spec/container. A driver is a row of DESIGN's driver table (D-DRV-1), not a plugin
// provider or registry class.
func engineDescribeFor(engine string) (spec.EngineCapability, bool) {
	if !container.IsEngineName(engine) {
		return spec.EngineCapability{}, false
	}
	out, err := container.InvokeEngineOp(engine, ops.OpEngineDescribe, nil)
	if err != nil {
		return spec.EngineCapability{}, false
	}
	var reply spec.EngineDescribeReply
	if err := json.Unmarshal(out, &reply); err != nil || reply.Capability == nil {
		return spec.EngineCapability{}, false
	}
	return *reply.Capability, true
}

// hostEngineBinary returns the binary the host drives its OWN local container storage with.
func hostEngineBinary() string {
	if cap, ok := engineDescribeFor("podman"); ok && cap.Binary != "" {
		return cap.Binary
	}
	return "podman"
}
