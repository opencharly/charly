package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// plugin_grpc.go — the OUT-OF-PROCESS plugin placement over the one method-table service
// (D-PROTO-1): a connected plugin is a pb.CharlyClient; the host reads its served capabilities and
// schema over `describe` and sends typed rows (provider_rows.go). The handshake, dispense key and
// go-plugin glue are spec/transport's.

// describe reads a connected plugin's capability manifest over its Charly service.
func describe(ctx context.Context, conn *transport.Conn) (*pb.Capabilities, error) {
	return conn.Charly.Describe(ctx, &pb.Empty{})
}

// describeBounded is describe with THE readiness bound (charly#588): the caller's context is
// context.Background() at every connect site, so a plugin child that completes the handshake and
// then never answers would park this unary call forever. The deadline is applied HERE, after the
// handshake, so a slow host go build before the connect and go-plugin's own spawn bound stay as
// they were.
func describeBounded(ctx context.Context, conn *transport.Conn, timeout time.Duration) (*pb.Capabilities, error) {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	caps, err := describe(rctx, conn)
	if err != nil && (errors.Is(rctx.Err(), context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded) {
		cause := rctx.Err()
		if cause == nil {
			cause = context.DeadlineExceeded
		}
		return nil, fmt.Errorf("readiness read timed out after %s: %w: %w", timeout, err, cause)
	}
	return caps, err
}

// executorInvoker is the capability to Invoke a deploy/step/builder op WITH a venue bound to the
// call (the host exec row resolves the live venue by identity). *grpcProvider implements it for an
// out-of-process plugin; a compiled-in plugin is handed an in-proc executor on its context instead.
type executorInvoker interface {
	InvokeWithExecutor(ctx context.Context, op *Operation, exec spec.DeployExecutor, build buildEngineContext, rebootable bool) (*Result, error)
}

// grpcProvider is a Provider backed by an out-of-process plugin's Charly service over go-plugin
// gRPC. It embeds capMeta and holds the dispensed connection and the plugin process id.
type grpcProvider struct {
	capMeta
	conn       *transport.Conn
	lifecycle  bool // set ONLY for a class:deploy capability bringing its OWN host-side venue lifecycle (F6)
	preresolve bool // set ONLY for a class:deploy capability declaring a host-side preresolve step (F6)
	pid        int
}

// Invoke sends the operation's row to the plugin's Charly service.
func (g *grpcProvider) Invoke(ctx context.Context, op *Operation) (*Result, error) {
	raw, err := invokeRow(ctx, g.conn.Charly, g.class, g.word, g.cmdParent, op.Identity, op.Op, op.Params, op.Env)
	if err != nil {
		return nil, err
	}
	return &Result{JSON: raw}, nil
}

// InvokeWithExecutor binds exec's venue in the host venues registry for the span of the call (the
// exec host row resolves it by identity), then sends the row. build and rebootable belong to the
// shared executorInvoker seam; the released host rows carry no host-build or step context.
func (g *grpcProvider) InvokeWithExecutor(ctx context.Context, op *Operation, exec spec.DeployExecutor, _ buildEngineContext, _ bool) (*Result, error) {
	if exec != nil {
		release := hostVenues().Register(venueIdentity(op), providerKey(g.class, g.word, g.cmdParent), exec)
		defer release()
	}
	return g.Invoke(ctx, op)
}

// InvokeWithHostReverse sends the row with no venue bound.
func (g *grpcProvider) InvokeWithHostReverse(ctx context.Context, op *Operation) (*Result, error) {
	return g.Invoke(ctx, op)
}

// venueIdentity is the identity a call binds its live venue under: the operation's node
// identity, else the provider word.
func venueIdentity(op *Operation) string {
	if op == nil {
		return ""
	}
	if op.Identity != "" {
		return op.Identity
	}
	return op.Reserved
}

// buildUnit lifts a connected plugin's Describe reply into a *PluginUnit: the gRPC-backed
// Providers AND the served CUE schema (source + per-capability input defs).
func buildUnit(conn *transport.Conn, caps *pb.Capabilities, pid int) (*PluginUnit, error) {
	providers, inputDefs, err := liftCapabilities(caps.GetProvided(), "plugin", func(meta capMeta, c *pb.ProvidedCapability) Provider {
		gp := &grpcProvider{capMeta: meta, conn: conn, pid: pid}
		if meta.class == ClassDeployTarget && c.GetLifecycle() {
			gp.lifecycle = true
		}
		if meta.class == ClassDeployTarget && c.GetPreresolve() {
			gp.preresolve = true
		}
		return gp
	})
	if err != nil {
		return nil, err
	}
	requires, err := liftRequirements(caps.GetRequires(), "plugin")
	if err != nil {
		return nil, err
	}
	return &PluginUnit{
		Providers: providers,
		Schema:    PluginSchema{CueSource: caps.GetSchemaCue(), InputDefs: inputDefs},
		Requires:  requires,
	}, nil
}
