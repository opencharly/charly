package main

import (
	"context"
	"encoding/json"

	"github.com/opencharly/spec/spec"
)

// leaseCounts reports whether identity's leases count: a command holds its deployment lock, or its driver does not
// answer that it is stopped or absent (D-HW-12).
func (s *stageHost) leaseCounts(ctx context.Context, identity spec.Ref) bool {
	if held, err := deploymentHeld(identity); err != nil || held {
		return true
	}
	load, n, err := s.call.node("lease", identity)
	if err != nil || n == nil {
		return true
	}
	out, err := s.call.readDeployment(ctx, load, n, opStatus, identity)
	if err != nil {
		return true
	}
	var status spec.StatusOutput
	if err := json.Unmarshal(out, &status); err != nil {
		return true
	}
	return status.State != "stopped" && status.State != "absent"
}
