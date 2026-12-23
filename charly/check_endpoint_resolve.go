package main

import (
	"context"
	"fmt"

	"github.com/opencharly/spec/checkhost"
	specexec "github.com/opencharly/spec/exec"
)

// check_endpoint_resolve.go — the host-side CheckContext legs for an IN-PROC (compiled-in) check
// verb: ResolveEndpoint resolves an in-venue TCP port to a host-reachable address through
// spec/checkhost from the live venue's descriptor (the same checkhost.EndpointForVenue an
// out-of-process verb calls plugin-side from its #CheckInput venue, D-VENUE-5, D-VERB-9), and the
// cleanup list closes any ssh -L forward the verb opened when the Invoke returns. ResolveImageLabel
// is retired (D-VENUE-5/D-VERB-8): a protocol verb reaches its provided endpoint by name through
// #CheckInput.endpoint.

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
