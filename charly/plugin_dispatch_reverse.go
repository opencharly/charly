package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/opencharly/spec/ops"
	"net/http"
	"time"

	"github.com/opencharly/sdk/buildcache"
	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// plugin_dispatch_reverse.go — the F10 reverse legs on ExecutorService: PLUGIN↔PLUGIN dispatch
// (InvokeProvider) + HOST-BUILD (HostBuild). Both are served on the SAME broker InvokeWithExecutor
// stands up for the calling plugin's Invoke, so any plugin running with a reverse channel
// (deploy/step/check/build) can reach them — the generalization of the RunHostStep ExternalPlugin
// arm (one fixed ops.OpExecute step) to "invoke ANY provider/op" + "request a host build".
//
// MIGRATION INVENTORY: this file's `kit` import (specexec.VenueFromDescriptor, the S1
// venue-scoped-executor-session re-materialization below) is UNTIL-FLOOR-SLIM-proper — it
// exits with the reverse-broker floor slimming, at which point the venue re-materialization
// this seam performs moves into the generic reverse-channel broker mechanism itself (clause-M,
// kernel-resident) rather than a per-file core call site.

// InvokeProvider dispatches op on another provider (class, reserved) on the calling plugin's
// behalf (F10) — the host is the dispatch BROKER (plugin→host→plugin), since it owns the registry.
// An OUT-OF-PROCESS target is Invoked WITH a venue executor + build context threaded onto a
// fresh nested broker (executorInvoker.InvokeWithExecutor — the SAME nested-broker shape
// RunHostStep's external-step dispatch drives too, generalized from a single fixed ops.OpExecute call
// to any class/op); an IN-PROC target (compiled-in/builtin) is Invoked directly. The
// target is resolved from the registry, falling back to a LAZY CONNECT (S2) on a miss — the
// target plugin need not have been referenced by anything ELSE already loaded; an unresolvable
// word (registered nowhere AND not connectable from the project's own candy closure) is a loud
// error.
//
// S1 — the venue-scoped-executor-session seam. By default the nested target is threaded the SAME
// venue executor the calling plugin was itself Invoked with (s.exec — nil when the caller holds
// none, e.g. a verb/kind Invoke with no deploy-context broker). A caller with no enclosing executor
// of its own may instead supply a SELF-DESCRIBED venue via req.VenueDescriptorJson (a marshalled
// spec.VenueDescriptor): the host re-materializes a FRESH DeployExecutor from it
// (specexec.VenueFromDescriptor, the SAME re-materialization candy/plugin-fleet's own PrepareVenue
// dispatch already goes through) and threads THAT instead of s.exec. Absent — byte-identical prior
// behavior.
//
// S2 — the lazy-connect fallback. A registry MISS falls back to connectPluginByWordRef (the SAME
// chain the credential/vm/kube host adapters already use) instead of failing immediately, so a
// plugin can InvokeProvider a peer that is declared in the project's candy closure but has not
// yet been connected by anything else. This reuses connectDeclaredKindPlugins' EXISTING
// inKindConnectPass re-entrancy guard unchanged: the fallback's own nested LoadConfig re-enters
// connectDeclaredKindPlugins exactly like any other connectPluginByWordRef caller, and that
// function's own top-of-body `if inKindConnectPass() { return }` already makes a nested pass a
// no-op — proven safe (no deadlock, no flag corruption) by
// TestInvokeProvider_LazyConnectFallback_DuringNestedKindConnectPass_NoDeadlock. No new guard is
// introduced; the fallback is a plain reuse of the existing chain.

// executorInvoker is the capability to Invoke a deploy/step/builder op WITH the E3b
// reverse channel: the provider stands up the host's ExecutorService on the go-plugin
// broker and the out-of-process plugin dials back to run shell/SSH ops on the live
// venue. Only *grpcProvider (the broker-carrying out-of-proc peer) implements it — a
// built-in verb runs in-proc and has no out-of-proc execute. Relocated here (K5-A item 2)
// from the now-deleted charly/plugin_step_external.go, whose SOLE OTHER content
// (externalPluginStepProvider, StepKindExternalPlugin's in-proc EmitOCI) is gone — the
// pod-overlay build-emit dispatch for that kind relocated into candy/plugin-installstep's
// "oci-dispatch" word, leaving zero live callers of EmitOCI/StepProvider. executorInvoker
// itself is unrelated to that removal — it is InvokeProvider's OWN out-of-process/in-proc
// discriminator (mirrors the build-context BuildEmitter marker interface, provider_verb.go)
// and is consumed by host_build_construct_step.go and provider_checkenv.go
// (host_build_pod_config.go was deleted in K-wave 2 cone R3).
type executorInvoker interface {
	InvokeWithExecutor(ctx context.Context, op *Operation, exec spec.DeployExecutor, build buildEngineContext, rebootable bool, cc *checkContextReverseServer) (*Result, error)
}

// canonicalProviderRef returns the canonical @github candy ref for a capability IDENTITY,
// read from the GENERATED provider-ref index — THE one word→ref lookup, class-agnostic (a
// deploy:pod substrate and a verb:libvirt verb resolve through the same table; boundary-law
// clause D). It replaces the former `substrateFallbackRef`, whose `class != ClassDeployTarget`
// branch was a "special case for a substrate vs a verb" (plan §4): the "known-substrate
// default" was never substrate-specific — it was simply "the index knows this identity". The
// caller's own ref still wins (the general escape hatch for an arbitrary out-of-tree candy the
// project references nowhere); "" means the index does not know the identity (nothing to
// connect).
func canonicalProviderRef(class ProviderClass, word, parent, callerRef string) string {
	if callerRef != "" {
		return callerRef
	}
	ref, ok := pluginProviderRef(providerKey(class, word, parent))
	if !ok || ref == "" {
		return ""
	}
	return "@" + ref
}

// InvokeProvider serves a PEER PLUGIN's request that the HOST perform a (class, word, op) provider
// call on its behalf — the reverse half of the peer↔peer seam, reached whenever a plugin's own
// exec.InvokeProvider callback comes back here.
//
// The work served is HOST work, and it is invisible to the caller's progress clock by construction.
// It runs either in THIS process (a compiled-in provider) or in a peer plugin
// process whose only route to this clock is its own reverse legs — and the overlay resolve
// (`build:generate` op=resolve) makes NONE: its whole host-FS prep (cleanStaleBuildDirs,
// createRemoteCandyCopies, the container image-store listing — host_prep.go, zero ex. calls) is
// local FS work. Meanwhile the CALLER is parked in this callback, so it burns no CPU either. So the
// clock that watches the caller (s.activity) must be heartbeated for exactly as long as the host is
// serving its request, which is what HostBuild above already does for the builds it runs on a
// plugin's behalf, and what startPluginActivityHeartbeat's doc states as the invariant ("host_build_cli
// and the host reverse legs wrap their blocking work with this"). InvokeProvider was the ONE host
// reverse leg that did not — measured on its own: a legitimately long prepare-venue was false-killed
// as idle at the no-progress window with `host reverse legs=2 (last 1m47.5s ago), CPU advances=1`,
// peer frozen at 33 ticks (#699, reproduced deterministically off a live bed with no bed needed).
//
// This does NOT widen the guard. The served call keeps its OWN idle bound (invokeProvider, below),
// so a wedged out-of-process peer still fails fast on that clock; its error propagates here and
// stops the heartbeat.
func (s *executorReverseServer) InvokeProvider(ctx context.Context, req *pb.InvokeProviderRequest) (*pb.InvokeReply, error) {
	var reply *pb.InvokeReply
	err := withActivityHeartbeatErr(s.activity, func() error {
		var serr error
		reply, serr = s.invokeProvider(ctx, req)
		return serr
	})
	return reply, err
}

// invokeProvider is InvokeProvider's body — the dispatch itself, split out only so the heartbeat
// above can wrap it (see InvokeProvider for why it must).
func (s *executorReverseServer) invokeProvider(ctx context.Context, req *pb.InvokeProviderRequest) (*pb.InvokeReply, error) {
	class := ProviderClass(req.GetClass())
	word := req.GetReserved()
	parent := req.GetCommandParent()
	prov, ok := providerRegistry.resolveIdentity(class, word, parent)
	if !ok {
		// A registry MISS lazily connects the peer by its ONE identity (class:word[:parent]).
		// The canonical ref comes from the generated index (canonicalProviderRef) — the SAME
		// table every other class reads, no per-class branch — so a nested `command:<word>:box`
		// miss connects the candy that serves THAT identity, never a bare-word twin. The caller's
		// own ExtraRef still wins when set. This is the single on-demand connect entry point.
		prov, ok = connectPluginByWordRef(class, word, parent, canonicalProviderRef(class, word, parent, req.GetExtraRef()))
	}
	if !ok {
		return nil, fmt.Errorf("InvokeProvider: no provider registered for %s (the target plugin must be loaded before a peer invokes it, and no connectable candy source provides it)", providerKey(class, word, parent))
	}
	// Fail fast on a hung PLUGIN→PLUGIN call, mirroring the host→plugin guard in
	// invokeTyped: the broker context a plugin passes back to the host carries no
	// deadline of its own, so a peer that never answers (the deploy-del teardown
	// deadlock — a plugin waiting on a peer that is itself waiting) would block this
	// goroutine in futex_wait forever. The bound is IDLE-based, not total-duration
	// (plugin_activity.go), and its progress signal is BOTH the host reverse legs AND
	// CPU/I/O advance in the watched process tree — the latter covers work the plugin
	// does entirely locally (its virsh/ssh retry children) and, for a COMPILED-IN peer,
	// the host children that carry its work (buildctl, the engine's load), without which
	// a legitimately long prepare-venue or cold build was false-killed (measured).
	var activity *pluginActivity
	if _, ok := ctx.Deadline(); !ok {
		activity = newProviderActivity(prov)
		var cancel context.CancelFunc
		ctx, cancel = idleBoundedContext(ctx, pluginInvokeNoProgressFor(class, req.GetOp()), activity)
		defer cancel()
	}
	op := &Operation{Reserved: word, Op: req.GetOp(), Params: req.GetParamsJson(), Env: req.GetEnvJson()}
	// The venue executor every branch below may need: the caller's own threaded executor (s.exec),
	// or — when the caller holds none of its own (S1) — one freshly re-materialized from a
	// caller-supplied self-description (req.VenueDescriptorJson). Resolved ONCE, shared by the
	// CheckVerbProvider branch (new) and the pre-existing executorInvoker branch.
	exec := s.exec
	if vdj := req.GetVenueDescriptorJson(); len(vdj) > 0 {
		var d spec.VenueDescriptor
		if derr := json.Unmarshal(vdj, &d); derr != nil {
			return nil, fmt.Errorf("InvokeProvider %s:%s: decode venue descriptor: %w", class, word, derr)
		}
		fresh, verr := specexec.VenueFromDescriptor(d)
		if verr != nil {
			return nil, fmt.Errorf("InvokeProvider %s:%s: materialize venue: %w", class, word, verr)
		}
		exec = fresh
	}
	var (
		res *Result
		err error
	)
	switch class {
	case ClassVerb:
		if op.Op == ops.OpRun {
			// K1-unblock W3 Unit B (operator ruling "path (a)"): a CheckVerbProvider target (a
			// compiled-in/builtin check verb) dispatched for its CHECK PROBE (ops.OpRun, the runtime
			// check selector — candy/plugin-check/verb_resolver.go) runs via RunVerb with a live
			// host CheckContext, never the generic Invoke — builtinVerbBase.Invoke is a deliberate
			// always-error stub (provider_verb.go), matching hostVerbResolver.RunVerb's own
			// normal-flow branch exactly (dispatch on the CAPABILITY CLASS + the generic op
			// selector, never a verb word — F11-clean). The ops.OpRun gate is load-bearing (P8b): a
			// state-provision verb (file/user/unix-group/…) is ALSO a CheckVerbProvider but its
			// build-emit rides ops.OpEmit, which must fall through to the generic Invoke (its
			// kitVerbActAdapter.Invoke(ops.OpEmit) → the act shell), not RunVerb (which would deref a
			// check-less minimal runner). charly's CheckVerbProvider.RunVerb is hard-typed to *hostVerbResolver
			// (not an interface), so the remote caller's context is built by constructing a
			// MINIMAL *kit.Runner from the request's env snapshot (decoded into the SAME
			// CUE-sourced spec.CheckEnv sdk/checkverb.go's out-of-process decode and
			// candy/plugin-check's marshal already share) and wrapping it in the SAME
			// hostVerbResolver/hostCheckContext this branch's normal (in-proc) callers use — R3:
			// reuses every existing host-only resolve leg (endpoint/graphics/cluster/image-label)
			// unchanged, no parallel CheckContext implementation. verbs/grammar/plan state are
			// never touched by RunVerb (only by RunPlan/RunOne), so leaving them nil is safe.
			var env spec.CheckEnv
			if len(req.GetEnvJson()) > 0 {
				_ = json.Unmarshal(req.GetEnvJson(), &env)
			}
			var op2 spec.Op
			if len(req.GetParamsJson()) > 0 {
				if derr := json.Unmarshal(req.GetParamsJson(), &op2); derr != nil {
					return nil, fmt.Errorf("InvokeProvider %s:%s: decode op: %w", class, word, derr)
				}
			}
			mode := spec.CheckModeLive
			if env.Mode == "box" {
				mode = spec.CheckModeBox
			}
			dialTimeout := time.Duration(env.DialTimeoutNs)
			if dialTimeout <= 0 {
				dialTimeout = 3 * time.Second // kit.NewRunner's zero-DialTimeout default
			}
			// The reverse-channel venue is FIXED for this single RunVerb (no in-plan SwapVenue), so
			// execFn returns the one materialized executor; box/instance/distros/mode ride the
			// CheckEnv snapshot; httpBase mirrors kit.NewRunner's zero-HTTPClient 10s default; there
			// is no scenario context (addBg nil → AddBackground is a no-op). No kit.Runner: the
			// carrier IS the CheckContext backing (#55 CHECK-ENGINE cone).
			fixedExec := exec
			carrier := &hostCheckCarrier{
				execFn:      func() spec.DeployExecutor { return fixedExec },
				mode:        mode,
				box:         env.Box,
				instance:    env.Instance,
				distros:     env.Distros,
				dialTimeout: dialTimeout,
				httpBase:    &http.Client{Timeout: 10 * time.Second},
				// The deployment's mcp_provide declarations ride the wire env (the plugin-side
				// live-VM gathers seed it from the resolved vm template, P4) — threaded through
				// the carrier so snapshotCheckEnv re-emits them on out-of-process verb dispatch.
				mcpProvide: env.MCPProvide,
				// The check-run candy source-dir map rides the wire env with it (the in-venue
				// sender — candy/plugin-check's pluginSnapshotCheckEnv — folds it from its own
				// runner's CandyDirs; spec #CheckEnv.candy_dirs, spec PR #121): the host-side
				// candy-dir map read off h.cc.CandyDirs() is forwarded, so an in-pod step's
				// relative artifact path anchors against the AUTHORING candy's source tree
				// IDENTICALLY to an out-of-pod step. Without this unwrap a baked-plan install
				// step reported "0 candies scanned".
				candyDirs: env.CandyDirs,
			}
			hvr := &hostVerbResolver{cc: carrier}
			var (
				cr      spec.CheckResult
				handled bool
			)
			if cv, isCV := prov.(CheckVerbProvider); isCV {
				cr = cv.RunVerb(ctx, hvr, &op2)
				handled = true
			} else if ip, isIP := prov.(*inprocProvider); isIP {
				// A COMPILED-IN plugin candy whose pb.ProviderServer ALSO implements the typed
				// spec.CheckVerbProvider contract (a command+verb candy like agentteams): dispatch the
				// verb in-proc with the live host CheckContext — the SAME adaptation
				// hostVerbResolver.RunVerb performs for the host-side walk, so a compiled-in verb
				// needing the executor (ResolveEndpoint/Exec) gets it without a broker (the mcp
				// pattern's sdk.NewCheckContext is out-of-process-only). The out-of-process placement
				// of the SAME candy runs the identical core via its pb Invoke with the broker
				// attached — placement-invisible, F8.
				if kv, isKV := ip.srv.(spec.CheckVerbProvider); isKV {
					res := kv.RunVerb(ctx, hostCheckContext{h: hvr}, &op2)
					cr = checkResultFromVerb(&op2, kv.Reserved(), res)
					handled = true
				}
			}
			if handled {
				hvr.runEndpointCleanups()
				resJSON, merr := json.Marshal(cr)
				if merr != nil {
					return nil, fmt.Errorf("InvokeProvider %s:%s: marshal result: %w", class, word, merr)
				}
				return &pb.InvokeReply{ResultJson: resJSON}, nil
			}
		}
		fallthrough
	default:
		if inv, isInv := prov.(executorInvoker); isInv {
			// OUT-OF-PROCESS target: thread the venue executor + build onto a nested reverse
			// channel (the nested-broker round-trip — the one-level RunHostStep ExternalPlugin
			// arm, generalized to any class/op).
			res, err = inv.InvokeWithExecutor(withDeploymentScope(withPluginActivity(ctx, activity), s.deployment.forProvider(class, word)), op, exec, s.build, s.rebootable, nil)
		} else {
			// IN-PROC target (compiled-in / builtin, non-verb): thread the in-proc reverse channel
			// carrying the SAME resolved venue executor + build the out-of-proc branch threads
			// (honoring any VenueDescriptor override), so the target's OWN HostBuild / InvokeProvider
			// callbacks reach the host — UNIFORM with the out-of-proc branch above. Before this the
			// in-proc branch threaded NOTHING, an incomplete wire-broker seam each caller patched with
			// a manual specexec.ContextWithExecutor (status-substrate / build / command dispatch). Every
			// in-proc target recovers this via specexec.ExecutorForInvoke(ctx) and FAIL-FASTS when absent
			// (RDD-enumerated: no in-proc target relies on the executor being absent), so completing
			// the seam only enables currently-broken callbacks; a pure-data target ignores it.
			inprocSrv := &executorReverseServer{exec: exec, build: s.build, rebootable: s.rebootable, activity: activity, deployment: s.deployment.forProvider(class, word)}
			// Thread the call's progress clock onto the peer's ctx too: its OWN reverse
			// legs (through inprocSrv) touch it, and — placement-invariantly — a peer that
			// reports forward progress can reach it via pluginActivityFrom.
			res, err = prov.Invoke(withPluginActivity(specexec.ContextWithExecutor(ctx, specexec.NewInProcExecutor(&inprocExecutorClient{srv: inprocSrv})), activity), op)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("InvokeProvider %s:%s op=%s: %w", class, word, op.Op, pluginInvokeErr(ctx, "InvokeProvider", err))
	}
	if res == nil {
		return &pb.InvokeReply{}, nil
	}
	return &pb.InvokeReply{ResultJson: res.JSON}, nil
}

// HostBuild runs the registered host-builder for kind on the calling plugin's behalf (F10) — the
// build ENGINE stays in core (podman/toolchain/Generator), so a plugin REQUESTS a host-side build
// and gets the builder's opaque result. The generalization of the RunHostStep per-step build legs
// to a standalone build request. M13/M14 register the image/kustomize builders onto this seam.
func (s *executorReverseServer) HostBuild(ctx context.Context, req *pb.HostBuildRequest) (*pb.HostBuildReply, error) {
	fn, ok := hostBuilderFor(req.GetKind())
	if !ok {
		return &pb.HostBuildReply{Error: fmt.Sprintf("no host-builder registered for kind %q", req.GetKind())}, nil
	}
	// Re-thread the live overlay-build inputs (M4): a lifecycle Invoke attached them to this
	// reverse server; the "overlay" builder reads them from the ctx (overlayBuildInputsFrom).
	if s.live != nil {
		ctx = withOverlayBuildInputs(ctx, s.live)
	}
	// Carry this call's progress clock onto the builder ctx: the "cli" host-builder
	// (host_build_cli) heartbeats it while its host child runs, so a long install is
	// seen as progress by the idle guard.
	ctx = withPluginActivity(ctx, s.activity)
	var result []byte
	err := withActivityHeartbeatErr(s.activity, func() error {
		var ferr error
		result, ferr = fn(ctx, req.GetSpecJson(), s.build)
		return ferr
	})
	if err != nil {
		return &pb.HostBuildReply{Error: err.Error()}, nil
	}
	return &pb.HostBuildReply{ResultJson: result}, nil
}

// DescribeProvider returns the CACHED capability metadata for another provider (class, word) —
// the metadata twin of InvokeProvider (K5-A item 2): a plugin needs to make a ROUTING decision
// about a peer provider (e.g. "does class:step word X declare Emits=true?") without holding its
// own copy of the provider registry, and without paying a live Invoke round-trip merely to ask a
// question about capability shape. capMeta (embedded in both grpcProvider and inprocProvider) IS
// the cache — populated ONCE at connect/register time via buildCapMeta — so this is a plain
// in-memory lookup + carrier-interface read, never a fresh Describe RPC to the target. found=false
// for an unresolvable (class, word) — mirrors InvokeProvider's own "not connected" outcome, but as
// a query result rather than an RPC error (a routing decision often wants to distinguish
// not-found from a transport failure, not treat both alike). Scoped to StepContract today — the
// ONE cached sub-shape oci_step_emit.go's relocation needs; extend with more capMeta-carried
// fields only when a real consumer needs them (never speculatively).
func (s *executorReverseServer) DescribeProvider(_ context.Context, req *pb.DescribeProviderRequest) (*pb.DescribeProviderReply, error) {
	prov, ok := providerRegistry.resolve(ProviderClass(req.GetClass()), req.GetWord())
	if !ok {
		return &pb.DescribeProviderReply{Found: false}, nil
	}
	reply := &pb.DescribeProviderReply{Found: true}
	if carrier, ok := prov.(spec.StepContractCarrier); ok {
		if sc, ok := carrier.DeclaredStepContract(); ok {
			reply.StepContract = &pb.StepContract{
				Scope: sc.Scope.String(),
				Venue: int32(sc.Venue),
				Gate:  string(sc.Gate),
				Emits: sc.Emits,
			}
		}
	}
	return reply, nil
}

// hostBuilder runs a host-side build for one kind: it interprets specJSON, runs the build engine
// (with the host buildEngineContext), and returns the opaque result JSON. The seam M13/M14 register
// the image/kustomize builders onto.
type hostBuilder func(ctx context.Context, specJSON []byte, build buildEngineContext) ([]byte, error)

// hostBuilders maps a HostBuild kind → its host-side builder. Populated at package-var init time
// (before any init(), like the substrate/preresolver registries), so the lookup is race-free.
var hostBuilders = map[string]hostBuilder{}

// registerHostBuilder records one host-builder kind (F10). Panics on a duplicate (a startup
// invariant, like registerCompiledPlugin).
func registerHostBuilder(kind string, fn hostBuilder) {
	if kind == "" || fn == nil {
		panic("registerHostBuilder: empty kind or nil builder")
	}
	if _, dup := hostBuilders[kind]; dup {
		panic(fmt.Sprintf("registerHostBuilder: duplicate host-builder for %q", kind))
	}
	hostBuilders[kind] = fn
}

// hostBuilderFor returns the registered host-builder for kind, if any.
func hostBuilderFor(kind string) (hostBuilder, bool) {
	fn, ok := hostBuilders[kind]
	return fn, ok
}

// typedHostBuilder adapts a typed host-builder onto the []byte hostBuilder wire: it decodes
// specJSON into In, runs fn, and marshals Out. Domain errors stay the builder's own convention
// (an in-band Reply.Error the fn sets before returning a nil error, or a Go error the fn returns);
// a DECODE failure is a host-side contract bug and returns a Go error tagged with label. This kills
// the per-builder json.Unmarshal/marshalJSON skeleton every host-builder used to hand-roll (R3).
func typedHostBuilder[In, Out any](label string, fn func(context.Context, In, buildEngineContext) (Out, error)) hostBuilder {
	return func(ctx context.Context, specJSON []byte, build buildEngineContext) ([]byte, error) {
		var in In
		if err := json.Unmarshal(specJSON, &in); err != nil {
			return nil, fmt.Errorf("%s host-build: decode request: %w", label, err)
		}
		out, err := fn(ctx, in, build)
		if err != nil {
			return nil, err
		}
		return marshalJSON(out)
	}
}

// pluginBinarySpec is the "plugin-binary" host-build request: the candy dir + provider name to
// `go build` on the host toolchain.
type pluginBinarySpec struct {
	CandyDir string `json:"candy_dir"`
	Name     string `json:"name"`
}

// hostBuildPluginBinary is the "plugin-binary" host-builder (F10): build a candy's plugin provider
// binary on the host (buildcache.Build — the ONE store-backed build cache), returning {"path": …}.
// The concrete host-build proving the HostBuild capability.
func hostBuildPluginBinary(ctx context.Context, spec pluginBinarySpec, _ buildEngineContext) (map[string]string, error) {
	if spec.CandyDir == "" || spec.Name == "" {
		return nil, fmt.Errorf("plugin-binary host-build: spec requires candy_dir + name")
	}
	res, err := buildcache.Build(ctx, buildcache.Request{SrcDir: spec.CandyDir, Name: spec.Name})
	if err != nil {
		return nil, err
	}
	return map[string]string{"path": res.ViewPath}, nil
}

// Register the plugin-binary host-builder at package-var init (before any init()), like the
// substrate/preresolver registries.
var _ = func() bool {
	registerHostBuilder("plugin-binary", typedHostBuilder("plugin-binary", hostBuildPluginBinary))
	return true
}()
