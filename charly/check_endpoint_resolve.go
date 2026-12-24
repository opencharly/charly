package main

import (
	"context"
	"fmt"

	"github.com/opencharly/spec/checkhost"
	specexec "github.com/opencharly/spec/exec"
)

// check_endpoint_resolve.go — a host address for a port inside a deployment (D-VENUE-5, D-VERB-9), and the end
// of the forwards opened for it.

// ResolveEndpoint resolves the current check target's venue-relative TCP port into a
// host-reachable "host:port" from the live venue executor.
func (h *hostVerbResolver) ResolveEndpoint(_ context.Context, port int) (string, error) {
	de := h.cc.Exec()
	if de == nil {
		return "", fmt.Errorf("no live venue to resolve port %d", port)
	}
	desc := specexec.DescriptorFromExecutor(de)
	ep, err := checkhost.EndpointForVenue(desc, port)
	if err != nil {
		return "", err
	}
	h.endpointCleanups = append(h.endpointCleanups, ep.Close)
	return ep.Addr, nil
}
