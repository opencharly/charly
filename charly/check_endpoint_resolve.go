package main

import (
	"context"
	"fmt"

	"github.com/opencharly/spec/checkhost"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// check_endpoint_resolve.go — the host-side CheckContext legs for an IN-PROC (compiled-in) check
// verb: ResolveEndpoint resolves an in-venue TCP port to a host-reachable address through
// spec/checkhost from the live venue's descriptor (the same checkhost.EndpointForVenue an
// out-of-process verb calls plugin-side from its #CheckInput venue, D-VENUE-5, D-VERB-9), and the
// cleanup list closes any ssh -L forward the verb opened when the Invoke returns. ResolveImageLabel
// is retired (D-VENUE-5/D-VERB-8): a protocol verb reaches its provided endpoint by name through
// #CheckInput.endpoint.

// graphicsEndpoint is the host-resolved dialable VM graphics endpoint (the in-proc twin of
// spec.CheckGraphicsEndpoint). Exactly one of Addr / Socket is set; Skip=true means no such device.
type graphicsEndpoint struct {
	Addr, Socket, Password string
	Skip                   bool
	SkipMessage            string
}

// runEndpointCleanups closes every forward opened during the verb's Invoke (LIFO). Called by
// invokeVerbProvider after the Invoke returns — the forward must outlive the plugin's dial.
func (h *hostVerbResolver) runEndpointCleanups() {
	for i := len(h.endpointCleanups) - 1; i >= 0; i-- {
		if h.endpointCleanups[i] != nil {
			h.endpointCleanups[i]()
		}
	}
	h.endpointCleanups = nil
}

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

// ResolveEndpoint is the in-process spec.CheckContext leg.
func (c hostCheckContext) ResolveEndpoint(ctx context.Context, port int) (string, error) {
	return c.h.ResolveEndpoint(ctx, port)
}

// ResolveGraphicsEndpoint is the in-process CheckContext leg for VM graphics endpoints.
func (c hostCheckContext) ResolveGraphicsEndpoint(_ context.Context, kind string) (spec.CheckGraphicsEndpoint, error) {
	ge, err := c.h.resolveVerbGraphics(kind)
	if err != nil {
		return spec.CheckGraphicsEndpoint{}, err
	}
	return spec.CheckGraphicsEndpoint{Addr: ge.Addr, Socket: ge.Socket, Password: ge.Password, Skip: ge.Skip, SkipMessage: ge.SkipMessage}, nil
}

// ResolveImageLabel is retired (D-VENUE-5/D-VERB-8): a verb reaches its provided endpoint by name
// through #CheckInput.endpoint.
func (c hostCheckContext) ResolveImageLabel(context.Context, string) (string, error) {
	return "", fmt.Errorf("ResolveImageLabel is retired by DESIGN D-VENUE-5/D-VERB-8: a protocol verb reaches the provided endpoint by its name through #CheckInput's endpoint map")
}

// resolveVNCPassword resolves a deployment's VNC ticket from the credential store (the
// VNC_PASSWORD env override first, then the instance-specific then image-level key). It stays
// HOST-side — the out-of-process plugin cannot reach the credential store; the credential is
// provisioned at DEPLOY time (the wayvnc / sway-desktop-vnc candy), not by the check verb.
func resolveVNCPassword(boxName, instance string) string {
	if instance != "" {
		key := boxName + "-" + instance
		val, _ := ResolveCredential("VNC_PASSWORD", CredServiceVNC, key, "")
		if val != "" {
			return val
		}
	}
	val, _ := ResolveCredential("VNC_PASSWORD", CredServiceVNC, boxName, "")
	return val
}
