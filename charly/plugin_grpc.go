package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/climodel"
	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// maxReverseChannelMsgBytes is the max gRPC message size (recv AND send) for the E3b
// reverse-channel server (ExecutorService + CheckContextService). go-plugin's default server
// caps messages at gRPC's 4 MiB, but a reverse ExecutorService call carries whole-FILE payloads
// — most notably vmPostApply delivering the ~27 MiB host `charly` binary into a guest via
// exec.PutFile — which overflows the 4 MiB default ("received message larger than max"). 512
// MiB comfortably covers the binary and any check-verb GetFile artifact with headroom.
const maxReverseChannelMsgBytes = 512 << 20 // 512 MiB

// This file is charly's side of the plugin wire: the server wrappers that expose
// charly's in-proc providerRegistry over gRPC (`__plugin serve`), and the client
// wrappers that turn a connected plugin's advertised capabilities into Providers.
// The handshake, dispense key, and go-plugin glue are shared with out-of-tree
// plugins via the importable plugin/sdk package (R3) — charly serves charly's
// Provider abstraction here; an external plugin serves the proto services directly
// via transport.Serve.

// ProvidedCap is one served capability plus the CUE def that validates its
// plugin_input — the structured form of the proto ProvidedCapability, carried on
// the servedSet and lifted onto a connected unit's schema.
type ProvidedCap struct {
	Class            ProviderClass
	Word             string
	InputDef         string
	CommandModelJson []byte
	CommandParent    string
}

// servedSet is the set of plugin UNITS a `__plugin serve` process exposes over
// gRPC: their providers, the union of their structured capabilities, and the
// concatenation of their self-contained CUE schemas (shipped over Describe so the
// host validates plugin_input against base & served — identical to an external).
type servedSet struct {
	calver    string
	byKey     map[string]Provider // capability identity → provider
	provided  []ProvidedCap       // sorted structured capability list
	schemaCUE string              // \n-joined concatenation of every unit's schema source
}

func newServedSet(calver string, units []PluginUnit) *servedSet {
	s := &servedSet{calver: calver, byKey: map[string]Provider{}}
	var schemas []string
	for _, u := range units {
		if u.Schema.CueSource != "" {
			schemas = append(schemas, u.Schema.CueSource)
		}
		for _, p := range u.Providers {
			k := providerIdentity(p)
			s.byKey[k] = p
			capability := ProvidedCap{Class: p.Class(), Word: p.Reserved(), InputDef: u.Schema.InputDefs[provKey(p.Class(), p.Reserved())], CommandParent: commandParentOf(p)}
			if carrier, ok := p.(interface{ commandModelPayload() []byte }); ok {
				capability.CommandModelJson = carrier.commandModelPayload()
			}
			s.provided = append(s.provided, capability)
		}
	}
	sort.Slice(s.provided, func(i, j int) bool {
		ki := providerKey(s.provided[i].Class, s.provided[i].Word, s.provided[i].CommandParent)
		kj := providerKey(s.provided[j].Class, s.provided[j].Word, s.provided[j].CommandParent)
		return ki < kj
	})
	s.schemaCUE = strings.Join(schemas, "\n")
	return s
}

// --- server side: charly's Provider registry over the proto services ---

type providerGRPCServer struct {
	pb.UnimplementedProviderServer
	set *servedSet
}

func (s *providerGRPCServer) Invoke(ctx context.Context, req *pb.InvokeRequest) (*pb.InvokeReply, error) {
	k := providerKey(ProviderClass(req.GetClass()), req.GetReserved(), req.GetCommandParent())
	p, ok := s.set.byKey[k]
	if !ok {
		return nil, fmt.Errorf("plugin serve: no provider %s", k)
	}
	out, err := p.Invoke(ctx, &Operation{
		Reserved: req.GetReserved(), Op: req.GetOp(),
		Params: req.GetParamsJson(), Env: req.GetEnvJson(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.InvokeReply{ResultJson: out.JSON}, nil
}

func (s *providerGRPCServer) InvokeStream(req *pb.InvokeRequest, srv pb.Provider_InvokeStreamServer) error {
	// Single-frame: a genuinely-streaming provider (record/logcat) is a follow-up
	// (StreamingProvider) — non-streaming providers send exactly one frame.
	rep, err := s.Invoke(srv.Context(), req)
	if err != nil {
		return err
	}
	return srv.Send(&pb.Frame{ResultJson: rep.GetResultJson()})
}

func (s *providerGRPCServer) Channel(srv pb.Provider_ChannelServer) error {
	open, err := transport.ReceiveChannelOpen(srv)
	if err != nil {
		return err
	}
	if handled, err := relayNestedTarget(open, srv); handled {
		return err
	}
	p, ok := s.set.byKey[open.GetClass()+":"+open.GetReserved()]
	if !ok {
		return fmt.Errorf("plugin serve: no provider %s:%s", open.GetClass(), open.GetReserved())
	}
	channel, ok := p.(transport.ChannelProvider)
	if !ok {
		return fmt.Errorf("plugin serve: provider %s:%s has no bidirectional channel", open.GetClass(), open.GetReserved())
	}
	return channel.OpenChannel(open, srv)
}

// relayNestedTarget consumes exactly one outer process+gRPC pair from the
// CUE-generated target chain. If another process+gRPC pair remains it opens the
// same Provider.Channel on that node. A terminal/tmux hop remains domain data
// for the selected provider, which is how tmux-over-gRPC composes with either
// local or SSH gRPC without a combination-specific implementation.
func relayNestedTarget(open *pb.ChannelFrame, upstream transport.ProviderChannel) (handled bool, returnErr error) {
	if len(open.GetTargetJson()) == 0 {
		return false, nil
	}
	var target spec.TargetSpec
	if err := json.Unmarshal(open.GetTargetJson(), &target); err != nil {
		return true, fmt.Errorf("provider channel target: %w", err)
	}
	if err := climodel.ValidateGenerated("#TargetSpec", target); err != nil {
		return true, fmt.Errorf("provider channel target: %w", err)
	}
	// Deployment is an orthogonal placement selector, not a transport kind.
	// Start the same fixed gRPC endpoint through the deployment executor, clear
	// only the selector, and leave the complete transport route for that Charly
	// node. This permits deployment→SSH→gRPC→tmux and every shorter composition
	// without a combination-specific branch.
	if target.Deployment != "" {
		reply, err := resolveCheckVenueReply(target.Deployment, target.Instance)
		if err != nil {
			return true, fmt.Errorf("provider channel deployment %q: %w", target.Deployment, err)
		}
		venueExec, err := checkVenueExecFromReply(reply, target.Deployment)
		if err != nil {
			return true, fmt.Errorf("provider channel deployment %q: %w", target.Deployment, err)
		}
		processExecutor, ok := venueExec.(spec.ProcessExecutor)
		if !ok {
			return true, fmt.Errorf("provider channel deployment %q (%s): %w", target.Deployment, venueExec.Venue(), spec.ErrNotSupported)
		}
		controllerBin, err := activeCharlyBinary()
		if err != nil {
			return true, fmt.Errorf("provider channel deployment %q endpoint bootstrap: %w", target.Deployment, err)
		}
		fmt.Fprintf(os.Stderr, "provider channel: bootstrap Charly endpoint for deployment %q on %s\n", target.Deployment, venueExec.Venue())
		remoteCharly, err := specexec.EnsureCharlyInDeployVenue(upstream.Context(), venueExec, controllerBin, CharlyVersion())
		if err != nil {
			return true, fmt.Errorf("provider channel deployment %q endpoint bootstrap: %w", target.Deployment, err)
		}
		fmt.Fprintf(os.Stderr, "provider channel: deployment %q endpoint ready at %s\n", target.Deployment, remoteCharly)
		process, err := processExecutor.StartProcess(upstream.Context(), spec.ProcessLaunch{Argv: []string{remoteCharly, "__agent-target", "serve", "--stdio"}, WorkingDir: target.WorkingDir})
		if err != nil {
			return true, fmt.Errorf("provider channel deployment %q process: %w", target.Deployment, err)
		}
		conn, client, err := transport.DialProcessProvider(upstream.Context(), process, transport.DialOptions{Stderr: os.Stderr})
		if err != nil {
			return true, fmt.Errorf("provider channel deployment %q gRPC: %w", target.Deployment, errors.Join(err, process.Close()))
		}
		defer func() { returnErr = errors.Join(returnErr, conn.Close()) }()
		target.Deployment = ""
		target.Instance = ""
		placed, err := json.Marshal(target)
		if err != nil {
			return true, err
		}
		open.TargetJson = placed
		downstream, err := transport.OpenProviderChannel(upstream.Context(), client, open)
		if err != nil {
			return true, err
		}
		return true, relayProviderChannels(upstream, downstream)
	}
	dialTarget, remainingTarget, hasProcessPair := splitTargetProcessPair(target)
	if !hasProcessPair {
		trimmed, err := json.Marshal(target)
		if err != nil {
			return true, err
		}
		open.TargetJson = trimmed
		return false, nil
	}
	trimmed, err := json.Marshal(remainingTarget)
	if err != nil {
		return true, err
	}
	open.TargetJson = trimmed
	controllerBin, err := activeCharlyBinary()
	if err != nil {
		return true, fmt.Errorf("provider channel %s endpoint bootstrap: %w", target.Hops[0].Transport, err)
	}
	dialOpts := transport.DialOptions{CharlyBinary: controllerBin, Stderr: os.Stderr}
	if dialTarget.Hops[0].Transport == "ssh" {
		sshExec := sshExecutorForTargetHop(dialTarget.Hops[0])
		fmt.Fprintf(os.Stderr, "provider channel: bootstrap Charly endpoint for SSH target %s\n", sshExec.Venue())
		remoteCharly, err := specexec.EnsureCharlyInDeployVenue(upstream.Context(), sshExec, controllerBin, CharlyVersion())
		if err != nil {
			return true, fmt.Errorf("provider channel SSH endpoint bootstrap for %s: %w", sshExec.Venue(), err)
		}
		fmt.Fprintf(os.Stderr, "provider channel: SSH endpoint ready at %s\n", remoteCharly)
		dialOpts.RemoteCharlyBinary = remoteCharly
	}
	conn, client, err := transport.DialProvider(upstream.Context(), dialTarget, dialOpts)
	if err != nil {
		return true, err
	}
	defer func() { returnErr = errors.Join(returnErr, conn.Close()) }()
	downstream, err := transport.OpenProviderChannel(upstream.Context(), client, open)
	if err != nil {
		return true, err
	}
	return true, relayProviderChannels(upstream, downstream)
}

// splitTargetProcessPair returns the complete route needed to dial exactly one
// process+gRPC boundary and the route that the responsible downstream Charly
// must continue consuming. Keeping these as two values is load-bearing: mutating
// the dial route before DialProvider would silently skip SSH or exec placement.
func splitTargetProcessPair(target spec.TargetSpec) (dial, remaining spec.TargetSpec, ok bool) {
	if len(target.Hops) < 2 || (target.Hops[0].Transport != "exec" && target.Hops[0].Transport != "ssh") || target.Hops[1].Transport != "grpc" {
		return spec.TargetSpec{}, target, false
	}
	dial = target
	dial.Hops = append([]spec.TargetHop(nil), target.Hops...)
	remaining = target
	remaining.Hops = append([]spec.TargetHop(nil), target.Hops[2:]...)
	return dial, remaining, true
}

func activeCharlyBinary() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve active Charly executable: %w", err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve active Charly executable path: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat active Charly executable %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("active Charly executable %s is not a regular file", path)
	}
	return path, nil
}

func sshExecutorForTargetHop(hop spec.TargetHop) *specexec.SSHExecutor {
	args := make([]string, 0, 2+2*len(hop.Options))
	if hop.IdentityFile != "" {
		args = append(args, "-i", hop.IdentityFile)
	}
	keys := make([]string, 0, len(hop.Options))
	for key := range hop.Options {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "-o", key+"="+hop.Options[key])
	}
	return &specexec.SSHExecutor{User: hop.User, Host: hop.Address, Port: int(hop.Port), Args: args}
}

func relayProviderChannels(upstream transport.ProviderChannel, downstream pb.Provider_ChannelClient) error {
	return transport.RelayChannel(upstream, downstream)
}

type metaGRPCServer struct {
	pb.UnimplementedPluginMetaServer
	set *servedSet
}

func (m *metaGRPCServer) Describe(_ context.Context, _ *pb.Empty) (*pb.Capabilities, error) {
	provided := make([]*pb.ProvidedCapability, 0, len(m.set.provided))
	for _, c := range m.set.provided {
		provided = append(provided, &pb.ProvidedCapability{Class: string(c.Class), Word: c.Word, InputDef: c.InputDef, CommandModelJson: c.CommandModelJson})
	}
	return &pb.Capabilities{
		Calver:    m.set.calver,
		Provided:  provided,
		SchemaCue: m.set.schemaCUE,
	}, nil
}

// --- client side: a connected plugin → charly Providers ---

// describe reads a connected plugin's capability manifest.
func describe(ctx context.Context, conn *transport.Conn) (*pb.Capabilities, error) {
	return conn.Meta.Describe(ctx, &pb.Empty{})
}

// describeBounded is describe with THE readiness bound (charly#588): the caller's context at every
// connect site is context.Background(), so a plugin child that completes the go-plugin handshake
// and then never answers leaves this unary call parked forever — the observed indefinite hang
// (host parked, child alive and idle, no error). The deadline is applied HERE, after the handshake,
// rather than around the whole connect, so a legitimately slow host `go build` before the
// connect and go-plugin's own spawn bound (StartTimeout) are left exactly as they were.
func describeBounded(ctx context.Context, conn *transport.Conn, timeout time.Duration) (*pb.Capabilities, error) {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	caps, err := describe(rctx, conn)
	if err != nil && (errors.Is(rctx.Err(), context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded) {
		// gRPC surfaces an expired deadline as a STATUS error, which errors.Is(err,
		// context.DeadlineExceeded) does NOT match — re-wrap it so the bound stays recognizable to
		// every caller above (the loader names the plugin and the phase; the test asserts the
		// deadline). Every other failure — including a caller's own context being cancelled, which
		// this bound must never claim as its own — is returned untouched.
		//
		// The STATUS CODE is part of the test, not only the local context's Err: with grpc
		// v1.83.2 (raised by sdk v0.2026294.1520) the call returns `code = DeadlineExceeded,
		// desc = stream terminated by RST_STREAM with error code: CANCEL` at the deadline while
		// rctx.Err() is still nil for a few microseconds — measured with a probe on the stuck-
		// Describe fixture: `err=rpc error: code = DeadlineExceeded … rctxErr=<nil> elapsed=5.001s`.
		// Classifying on rctx.Err() alone therefore turned a bounded wait into an undiagnosable
		// "refusal" (charly#588 ask #2). A caller cancellation arrives as codes.Canceled with
		// rctx.Err()==context.Canceled, so it still falls through untouched.
		cause := rctx.Err()
		if cause == nil {
			cause = context.DeadlineExceeded
		}
		return nil, fmt.Errorf("readiness read timed out after %s: %w: %w", timeout, err, cause)
	}
	return caps, err
}

// grpcProvider is a Provider backed by a remote plugin over gRPC — the
// out-of-process peer of a built-in. Call sites never distinguish the two. It embeds capMeta (the
// shared class/word + carrier methods, R3) and adds ONLY the out-of-process extras: the gRPC
// connection/broker, the executorInvoker reverse channel (InvokeWithExecutor), and the deploy
// lifecycle/preresolve flags (grpc-only — a substrate lifecycle needs the reverse channel, so the
// executorInvoker discriminator, satisfied SOLELY by *grpcProvider, is what routes it).
type grpcProvider struct {
	capMeta
	conn       *transport.Conn
	lifecycle  bool // set ONLY for a class:deploy capability bringing its OWN host-side venue lifecycle (F6)
	preresolve bool // set ONLY for a class:deploy capability declaring a host-side preresolve step (F6)
	// pid is the out-of-process plugin's OS process id, captured at connect. The plugin
	// call idle guard polls this process's CPU as a progress signal, so work the plugin
	// does ENTIRELY LOCALLY (its own virsh/ssh retry children) is seen as progress — the
	// gap that false-killed a legitimately-booting ISO guest (plugin_activity.go). 0 for
	// an in-proc provider (no separate process).
	pid int
}

func (g *grpcProvider) Invoke(ctx context.Context, op *Operation) (*Result, error) {
	rep, err := g.conn.Provider.Invoke(ctx, &pb.InvokeRequest{
		Reserved: op.Reserved, Op: op.Op, ParamsJson: op.Params, EnvJson: op.Env, Class: string(g.class),
		CommandParent: g.cmdParent,
	})
	if err != nil {
		return nil, err
	}
	return &Result{JSON: rep.GetResultJson()}, nil
}

// OpenChannel makes the generic bidirectional channel placement-invisible. It
// forwards the already-validated open frame and then relays both directions;
// agent and terminal semantics remain entirely in the target plugin.
func (g *grpcProvider) OpenChannel(open *pb.ChannelFrame, upstream transport.ProviderChannel) error {
	downstream, err := transport.OpenProviderChannel(upstream.Context(), g.conn.Provider, open)
	if err != nil {
		return err
	}
	return relayProviderChannels(upstream, downstream)
}

// InvokeWithExecutor invokes a deploy/step/builder op WITH the E3b reverse channel: it
// stands up the host's ExecutorService (delegating to exec) on this connection's
// go-plugin broker, passes the broker id in the request, and the out-of-process plugin
// dials back to run shell/SSH ops on exec's real venue. The reverse server lives for
// the duration of the (synchronous) Invoke. `build` is the host-engine context the
// RunHostStep leg needs (the project Config + dir + DistroCfg for a Builder/SystemPackages
// host step); the zero value is fine for a deploy/step with no host-engine step to drive.
// `rebootable` marks the venue as a charly-owned guest a RebootStep may reboot mid-walk (a
// VM); false (the default) makes a RebootStep skip-and-note (a host venue is never rebooted).
// Falls back to a plain Invoke (broker id 0) when the connection has no broker (an in-proc
// transport) or no executor is given.
func (g *grpcProvider) InvokeWithExecutor(ctx context.Context, op *Operation, exec spec.DeployExecutor, build buildEngineContext, rebootable bool, cc *checkContextReverseServer) (*Result, error) {
	var reverse *executorReverseServer
	if exec != nil {
		reverse = &executorReverseServer{exec: exec, build: build, rebootable: rebootable, live: overlayBuildInputsFrom(ctx), activity: pluginActivityFrom(ctx), deployment: deploymentScopeFrom(ctx)}
	}
	return g.invokeWithReverse(ctx, op, reverse, cc)
}

// InvokeWithHostReverse invokes an op WITH the host reverse channel but with NO venue: the
// dispatch's work needs the host REGISTRY (InvokeProvider / HostBuild / RunHostStep /
// DescribeProvider) and no shell on any venue. The COMMAND class is the canonical such caller —
// `charly pipeline run` reaches the workflow engine host-side via
// InvokeProvider("workflow", <engine>, "workflow-run") and never touches a shell, because the
// ENGINE owns execution (candy/plugin-lobster executes its own steps).
//
// It is the out-of-process twin of hostInProcCtx() (plugin_inproc_reverse.go), which threads the
// SAME construction into a COMPILED-IN plugin's Invoke: one venue-less reverse channel, two
// transports, so a command candy's ops.OpRun handler behaves identically in either placement (F8).
// A venue op asked of this channel is answered by the NAMED venue-less error (errNoVenue), never a
// nil dereference inside the host process.
//
// Its existence is the fix for opencharly/charly#1006: before it, the out-of-process command route
// had no way to reach the host at all (it syscall.Exec'd the plugin, see dispatchCommand), so every
// InvokeProvider from a command plugin died "no host executor".
func (g *grpcProvider) InvokeWithHostReverse(ctx context.Context, op *Operation) (*Result, error) {
	return g.invokeWithReverse(ctx, op, &executorReverseServer{activity: pluginActivityFrom(ctx)}, nil)
}

// invokeWithReverse is the ONE broker-standing-up implementation behind both reverse-channel entry
// points (R2): the caller decides WHICH reverse services to serve (a live-venue ExecutorService, a
// venue-less one, a CheckContextService, or a combination) and this stands them up on the
// connection's go-plugin broker, passes the broker id in the request, and stops the server when the
// (synchronous) Invoke returns. A nil reverse and nil cc mean the dispatch attached nothing, which
// is the plain-Invoke case (broker id 0) an in-proc transport or a broker-less connection needs.
func (g *grpcProvider) invokeWithReverse(ctx context.Context, op *Operation, reverse *executorReverseServer, cc *checkContextReverseServer) (*Result, error) {
	var brokerID uint32
	if g.conn.Broker != nil && (reverse != nil || cc != nil) {
		id := g.conn.Broker.NextId()
		// srv is WRITTEN by the AcceptAndServe callback (which runs on the broker-accept
		// goroutine below) and READ by the deferred Stop() on THIS goroutine after Invoke
		// returns — a cross-goroutine handoff that must be synchronized (an unguarded
		// `var srv *grpc.Server` was a data race the -race detector flags). An atomic pointer
		// gives the happens-before edge without a serialize-to-hide: the callback Stores the
		// server it built, the deferred Load reads it (or nil if the plugin never dialed back
		// and the callback never ran — nothing to stop).
		var srv atomic.Pointer[grpc.Server]
		go g.conn.Broker.AcceptAndServe(id, func(opts []grpc.ServerOption) *grpc.Server {
			// Raise the message-size cap above gRPC's 4 MiB default so a whole-file reverse
			// call (vmPostApply's ~27 MiB charly PutFile) is not rejected (maxReverseChannelMsgBytes).
			s := grpc.NewServer(append(opts, grpc.MaxRecvMsgSize(maxReverseChannelMsgBytes), grpc.MaxSendMsgSize(maxReverseChannelMsgBytes))...)
			// Both reverse services share ONE broker id, registered on ONE server: a
			// deploy/step op supplies a live-venue reverse server (ExecutorService); a
			// host-coupled check verb supplies BOTH that and cc (CheckContextService for
			// HTTPDo/AddBackground — F2); a COMMAND-class dispatch supplies the venue-less
			// reverse server (ExecutorService only, registry legs only).
			if reverse != nil {
				pb.RegisterExecutorServiceServer(s, reverse)
			}
			if cc != nil {
				pb.RegisterCheckContextServiceServer(s, cc)
			}
			srv.Store(s)
			return s
		})
		defer func() {
			if s := srv.Load(); s != nil {
				s.Stop()
			}
		}()
		brokerID = id
	}
	rep, err := g.conn.Provider.Invoke(ctx, &pb.InvokeRequest{
		Reserved: op.Reserved, Op: op.Op, ParamsJson: op.Params, EnvJson: op.Env,
		Class: string(g.class), ExecutorBrokerId: brokerID,
	})
	if err != nil {
		return nil, err
	}
	return &Result{JSON: rep.GetResultJson()}, nil
}

// buildUnit lifts a connected plugin's Describe reply into a *PluginUnit: the
// gRPC-backed Providers AND the served CUE schema (source + per-capability input
// defs). This is THE client-side construction — identical for an external plugin
// and a builtin served out-of-process; the host never reads a candy schema/ dir.
func buildUnit(conn *transport.Conn, caps *pb.Capabilities, pid int) (*PluginUnit, error) {
	// No version gate: the wireframe contract is the CUE schema the plugin serves over
	// Describe (caps.SchemaCue), spliced onto the host base by registerPluginUnitSchema —
	// a capability gap there is a hard schema error. The go-plugin handshake already
	// rejected a transport-incompatible binary before Describe.
	// The capability-lift loop is shared with buildUnitInProc via liftCapabilities (R3); the grpc
	// factory adds the out-of-process extras — the connection plus the class:deploy lifecycle /
	// preresolve flags (F6), which ONLY *grpcProvider carries (they need the reverse channel, and
	// the executorInvoker discriminator is satisfied SOLELY by *grpcProvider).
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
