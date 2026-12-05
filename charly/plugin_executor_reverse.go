package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/opencharly/spec/ops"
	"os"
	"strings"

	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/poll"
	"github.com/opencharly/spec/proc"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// executorReverseServer is the HOST side of the E3b reverse channel: it serves the
// proto ExecutorService by delegating to a live DeployExecutor (ShellExecutor /
// SSHExecutor / NestedExecutor). A deploy/step/builder provider's executor holds live
// OS resources (shell FDs, SSH connections) that cannot cross a process boundary, so
// an OUT-OF-PROCESS plugin never holds it — instead the host stands one of these up on
// the go-plugin GRPCBroker per deploy Invoke, passes its broker id in
// InvokeRequest.executor_broker_id, and the plugin dials back to run ops on the real
// venue. Built-in providers use the typed DeployExecutor directly (no wire).
type executorReverseServer struct {
	pb.UnimplementedExecutorServiceServer
	exec spec.DeployExecutor
	// build is the host BUILD-ENGINE context (project Config + dir) the RunHostStep host-engine
	// leg needs to run a BuilderStep's host build (dispatchBuildEnsure + BuilderRun resolve
	// a short / namespace-qualified builder image and fall back to a local `charly box
	// build`). Zero value for a verb/kind/deploy Invoke that never drives RunHostStep.
	build buildEngineContext
	// rebootable marks the venue as a charly-owned guest a RebootStep may reboot mid-walk (a
	// VM, set by the vm deploy substrate via InvokeWithExecutor). false (the default) makes a
	// RebootStep skip-and-note — a host venue (target:local, host:local or host:user@machine)
	// is NEVER rebooted by a plugin walk (the prior in-proc LocalDeployTarget skipped+warned).
	rebootable bool
	// live carries the LIVE (non-serializable) overlay-build inputs — the compiled InstallPlans +
	// the nested-venue parent executor/node — a pod lifecycle plugin's HostBuild("overlay") needs
	// but cannot receive across the []byte wire (M4). The host proxy attaches it (via the Invoke
	// ctx, read by InvokeWithExecutor); the HostBuild handler re-threads it onto the builder ctx.
	// nil for every non-lifecycle Invoke.
	live *overlayBuildInputs
	// activity is THIS call's forward-progress clock (plugin_activity.go). Every host
	// leg below touches it, so the idle guard can tell a progressing long rebuild from a
	// wedged plugin. nil for a server with no guard (a short in-proc dispatch) — touches
	// are then no-ops.
	activity *pluginActivity
	// deployment is the deployment this dispatch operates on, and whether this server's caller owns
	// its kind — the D-PROTO-12 scope of the host `get`/`put`/`state_commit` (plugin_host_state.go).
	// nil for every dispatch that serves no deployment: a `state` call there is denied.
	deployment *deploymentScope
}

// errNoVenue is the NAMED answer a VENUE-LESS reverse channel gives a venue op.
var errNoVenue = errors.New("this dispatch carries no venue executor: the host reverse channel serves the REGISTRY legs only (InvokeProvider / HostBuild / DescribeProvider), so a venue op cannot be served here")

// venue returns this server's live executor, or errNoVenue when the dispatch attached none.
//
// A reverse server is stood up for two DIFFERENT kinds of dispatch, and only one of them has a
// venue: a deploy/step/builder/check-verb Invoke carries a live executor (s.exec), while a
// COMMAND-class Invoke carries none by construction — its handler needs the host REGISTRY
// (InvokeProvider to reach the workflow engine, HostBuild, DescribeProvider), and it runs no shell
// on any venue. Before this accessor the second kind carried a NIL executor and the first venue leg
// dereferenced it, so a command plugin asking for a venue PANICKED inside the charly host process
// instead of receiving an error it could report. The two placements share the accessor: the
// in-proc twin (hostInProcCtx) has always built exactly this venue-less shape.
func (s *executorReverseServer) venue() (spec.DeployExecutor, error) {
	if s.exec == nil {
		return nil, errNoVenue
	}
	return s.exec, nil
}

func (s *executorReverseServer) Venue(context.Context, *pb.Empty) (*pb.VenueReply, error) {
	exec, err := s.venue()
	if err != nil {
		return nil, err
	}
	return &pb.VenueReply{Venue: exec.Venue()}, nil
}

func (s *executorReverseServer) RunSystem(ctx context.Context, req *pb.RunRequest) (*pb.RunReply, error) {
	exec, err := s.venue()
	if err != nil {
		return &pb.RunReply{Error: err.Error()}, nil
	}
	return withActivityHeartbeat(s.activity, func() (*pb.RunReply, error) {
		return runReply(exec.RunSystem(ctx, req.GetScript(), decodeReverseEmitOpts(req.GetOptsJson())))
	})
}

func (s *executorReverseServer) RunUser(ctx context.Context, req *pb.RunRequest) (*pb.RunReply, error) {
	exec, err := s.venue()
	if err != nil {
		return &pb.RunReply{Error: err.Error()}, nil
	}
	return withActivityHeartbeat(s.activity, func() (*pb.RunReply, error) {
		return runReply(exec.RunUser(ctx, req.GetScript(), decodeReverseEmitOpts(req.GetOptsJson())))
	})
}

// PutFile is the deploy/step file-PLACEMENT leg: an OUT-OF-PROCESS deploy/step plugin
// that EXECUTES an InstallPlan's steps pushes file content (a service unit, an env.d
// file, the charly binary, a builder artifact) onto the venue. The plugin holds no
// venue filesystem across the process boundary, so it ships the bytes; the host
// materializes them to a private temp file and delegates to the live
// DeployExecutor.PutFile (a plain os.WriteFile for ShellExecutor, scp+install for
// SSHExecutor), preserving the owner_root → root:root semantics. The gRPC call itself
// succeeds; a placement failure travels in PutFileReply.Error (the runReply convention).
func (s *executorReverseServer) PutFile(ctx context.Context, req *pb.PutFileRequest) (*pb.PutFileReply, error) {
	exec, verr := s.venue()
	if verr != nil {
		return &pb.PutFileReply{Error: verr.Error()}, nil
	}
	// Held for the whole transfer: the executor reads it BY PATH (scp for SSHExecutor), so the
	// stale-temp sweep of a concurrent charly must not reap it while the copy runs.
	tmp, release, err := proc.CreateTempHeld("", "charly-putfile-*")
	if err != nil {
		return &pb.PutFileReply{Error: err.Error()}, nil
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
		proc.UnregisterTempCleanup(tmpPath)
		release()
	}()
	if _, err := tmp.Write(req.GetContent()); err != nil {
		_ = tmp.Close()
		return &pb.PutFileReply{Error: err.Error()}, nil
	}
	if err := tmp.Close(); err != nil {
		return &pb.PutFileReply{Error: err.Error()}, nil
	}
	// The transfer itself may outlive the no-progress window (a large file over ssh);
	// heartbeat it so the enclosing call is seen as progressing.
	err = withActivityHeartbeatErr(s.activity, func() error {
		return exec.PutFile(ctx, tmpPath, req.GetPath(), req.GetMode(), req.GetOwnerRoot(), decodeReverseEmitOpts(req.GetOptsJson()))
	})
	return &pb.PutFileReply{Error: errString(err)}, nil
}

// RunCapture is the CHECK-VERB capture leg: an out-of-process exec-based check verb
// (record/dbus — and wl when it externalizes) probes the live venue by capturing
// stdout/stderr/exit. No root
// escalation — the verb's script adds sudo if it needs it. The gRPC call itself
// succeeds; an execution failure (not a non-zero exit) travels in CaptureReply.Error.
func (s *executorReverseServer) RunCapture(ctx context.Context, req *pb.RunRequest) (*pb.CaptureReply, error) {
	return withActivityHeartbeat(s.activity, func() (*pb.CaptureReply, error) {
		return s.runCapture(ctx, req)
	})
}

func (s *executorReverseServer) runCapture(ctx context.Context, req *pb.RunRequest) (*pb.CaptureReply, error) {
	exec, verr := s.venue()
	if verr != nil {
		return &pb.CaptureReply{Error: verr.Error()}, nil
	}
	stdout, stderr, exit, err := exec.RunCapture(ctx, req.GetScript())
	return &pb.CaptureReply{Stdout: stdout, Stderr: stderr, ExitCode: int32(exit), Error: errString(err)}, nil
}

// RunInteractive is the F12 LIVE-TTY leg: this server runs IN the charly host process, so
// s.exec.RunInteractive inherits the host's os.Stdin/os.Stdout/os.Stderr = the OPERATOR's
// terminal. Stdio never crosses the wire — only the script came in and the exit code goes back.
// The pod plugin's OpAttach drives it for `charly shell`/`charly cmd`. Not deadlined (the TTY owns
// its lifetime).
func (s *executorReverseServer) RunInteractive(ctx context.Context, req *pb.RunRequest) (*pb.LiveReply, error) {
	exec, verr := s.venue()
	if verr != nil {
		return &pb.LiveReply{Error: verr.Error()}, nil
	}
	return withActivityHeartbeat(s.activity, func() (*pb.LiveReply, error) {
		exit, err := exec.RunInteractive(ctx, req.GetScript())
		return &pb.LiveReply{ExitCode: int32(exit), Error: errString(err)}, nil
	})
}

// RunStream is the F12 LIVE-OUTPUT leg (charly logs --follow): streams stdout/stderr to the
// operator's terminal (host-held); only script→exit crosses the wire. A `logs --follow`
// runs for as long as the operator watches (bounded only by the TTY, like RunInteractive),
// so it is heartbeated for its whole duration — otherwise the idle guard would kill a
// perfectly-progressing quiet stream.
func (s *executorReverseServer) RunStream(ctx context.Context, req *pb.RunRequest) (*pb.LiveReply, error) {
	exec, verr := s.venue()
	if verr != nil {
		return &pb.LiveReply{Error: verr.Error()}, nil
	}
	return withActivityHeartbeat(s.activity, func() (*pb.LiveReply, error) {
		exit, err := exec.RunStream(ctx, req.GetScript())
		return &pb.LiveReply{ExitCode: int32(exit), Error: errString(err)}, nil
	})
}

// GetFile is the CHECK-VERB artifact-pull leg: a verb that produces a file on the venue
// (a record .cast / a screenshot) reads it back to the host. asRoot reads via sudo.
func (s *executorReverseServer) GetFile(ctx context.Context, req *pb.GetFileRequest) (*pb.GetFileReply, error) {
	return withActivityHeartbeat(s.activity, func() (*pb.GetFileReply, error) {
		return s.getFile(ctx, req)
	})
}

func (s *executorReverseServer) getFile(ctx context.Context, req *pb.GetFileRequest) (*pb.GetFileReply, error) {
	exec, verr := s.venue()
	if verr != nil {
		return &pb.GetFileReply{Error: verr.Error()}, nil
	}
	content, err := exec.GetFile(ctx, req.GetPath(), req.GetAsRoot(), decodeReverseEmitOpts(req.GetOptsJson()))
	return &pb.GetFileReply{Content: content, Error: errString(err)}, nil
}

// RunHostStep is the HOST-ENGINE channel leg (the generalization of the former F3 build channel): an
// OUT-OF-PROCESS deploy/step plugin walking an InstallPlan hits one of the seven step kinds
// it CANNOT execute itself because each needs in-core host machinery that cannot move into
// the leaf plugin/kit package — BuilderStep (podman / BuilderRun / dispatchBuildEnsure),
// LocalPkgInstallStep (makepkg + pacman/dnf/apt), SystemPackagesStep (the format's
// phase.install.host template, rendered from the project DistroConfig), an ExtractStep (the
// machine-venue materialization of a candy's `extract:` entries — podman create/cp/rm + tar on
// the host, shipped into the venue over the executor), an act-verb OpStep
// (a builtin ProvisionActor shell that needs the in-proc provider registry), an
// ExternalPluginStep (a verb served by ANOTHER out-of-process plugin, dispatched over a
// NESTED reverse channel), or a RebootStep (reboot a charly-owned VM guest + wait for the
// deterministic boot_id change — only on a rebootable venue; skip-and-noted on a host venue).
// The plugin dials back here; the host reconstructs the concrete
// step from its serializable view, runs the EXISTING in-core machinery on the host (the
// SAME helpers the in-proc deploy targets use — no second implementation, R3), applies the
// effect onto the venue via s.exec, and returns the step's recorded ReverseOps so the
// plugin folds them into its DeployReply (record-and-replay teardown). Every OTHER
// (plugin-renderable) kind the plugin EXECUTES itself via the RunSystem/RunUser/PutFile
// legs — reaching RunHostStep with one is a plugin-walk bug (loud error). The plugin owns
// the plan WALK ordering; the host owns the host ENGINE. A host-engine/apply failure rides
// the reply's error field (the RPC itself succeeds, like runReply).
func (s *executorReverseServer) RunHostStep(ctx context.Context, req *pb.HostStepRequest) (*pb.HostStepReply, error) {
	return withActivityHeartbeat(s.activity, func() (*pb.HostStepReply, error) {
		return s.runHostStep(ctx, req)
	})
}

func (s *executorReverseServer) runHostStep(ctx context.Context, req *pb.HostStepRequest) (*pb.HostStepReply, error) {
	// Every RunHostStep arm applies its effect onto the venue through s.exec (HostStepDeps.Exec,
	// the RebootStep's rebootVenueAndWait, the act-verb shell), so a venue-less channel must
	// refuse the leg BY NAME rather than hand a nil executor to the host engine.
	if _, verr := s.venue(); verr != nil {
		return &pb.HostStepReply{Error: verr.Error()}, nil
	}
	var view spec.InstallStepView
	if err := json.Unmarshal(req.GetStepJson(), &view); err != nil {
		return &pb.HostStepReply{Error: fmt.Sprintf("decode step view: %v", err)}, nil
	}
	step, err := spec.StepFromView(view)
	if err != nil {
		return &pb.HostStepReply{Error: err.Error()}, nil
	}
	opts := decodeReverseEmitOpts(req.GetOptsJson())

	var reverseOps []spec.ReverseOp
	switch st := step.(type) {
	case *spec.BuilderStep:
		// The Builder / LocalPkgInstall / SystemPackages deploy-leg BODIES run plugin-side now
		// (candy/plugin-installstep's ops.OpExecute, #55 coneD finale) so this file stops importing
		// sdk/deploykit. The wire-broker dispatch STAYS core-M (this switch); the body is served
		// over the SAME InvokeProvider(ClassStep, <word>, ops.OpExecute) seam the ExternalPluginStep
		// + ExternalStep arms below use (R3 — one shared dispatch). The image resolve/ensure
		// seams are INJECTED closures (deploykit.RunVenueBuilderStep imports no *Config) closing
		// over s.build.Cfg/s.build.ProjectDir — the one genuine core dependency (coneK1b's #8
		// keeps resolveImageRefForEnsure's definition; this is its caller, relocated). The
		// closures + the TYPED venue executor + DistroCfg + opts are live, non-serializable
		// values, so they thread via specexec.ContextWithHostStepDeps (in-proc, the overlayBuildInputs
		// pattern — charly/build_overlay.go threads live plans + the parent venue the same way).
		resolveImage := func(img string) (string, error) {
			return resolveImageRefForEnsure(img, s.build.Cfg, s.build.ProjectDir)
		}
		ensureImage := func(ctx context.Context, img string) error {
			return dispatchBuildEnsure(ctx, img, s.build.ProjectDir, "")
		}
		deps := &specexec.HostStepDeps{Exec: s.exec, ResolveImage: resolveImage, EnsureImage: ensureImage, DistroCfg: s.build.DistroCfg, Opts: opts}
		reply, rerr := s.invokeExternalStep(specexec.ContextWithHostStepDeps(ctx, deps), ClassStep, spec.PluginEmitStepWords[spec.StepKindBuilder], req.GetStepJson())
		if rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = reply.ReverseOps
	case *spec.LocalPkgInstallStep:
		// The LocalPkgInstall body (deploykit.VenueHasPkgManager + ExecLocalPkgInstall) runs
		// plugin-side; only the typed venue executor + opts thread (no closures/DistroCfg needed).
		deps := &specexec.HostStepDeps{Exec: s.exec, DistroCfg: s.build.DistroCfg, Opts: opts}
		reply, rerr := s.invokeExternalStep(specexec.ContextWithHostStepDeps(ctx, deps), ClassStep, spec.PluginEmitStepWords[spec.StepKindLocalPkgInstall], req.GetStepJson())
		if rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = reply.ReverseOps
	case *spec.SystemPackagesStep:
		// The SystemPackages body (deploykit.RenderHostPackageCommand over the resolved
		// DistroCfg + RunSystem on the venue) runs plugin-side; the DistroCfg threads via
		// HostStepDeps (the plugin cannot reach the host's distro vocabulary otherwise).
		deps := &specexec.HostStepDeps{Exec: s.exec, DistroCfg: s.build.DistroCfg, Opts: opts}
		reply, rerr := s.invokeExternalStep(specexec.ContextWithHostStepDeps(ctx, deps), ClassStep, spec.PluginEmitStepWords[spec.StepKindSystemPackages], req.GetStepJson())
		if rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = reply.ReverseOps
	case *spec.ExtractStep:
		// The Extract body (deploykit.RunVenueExtractStep — podman create/cp/rm + tar on the
		// host, PutFile + extract on the venue) runs plugin-side; it needs the SAME
		// image-resolve/ensure closures the Builder leg injects (the source image must be
		// present in the host store before the throwaway container is created), so the deps
		// thread identically.
		resolveImage := func(img string) (string, error) {
			return resolveImageRefForEnsure(img, s.build.Cfg, s.build.ProjectDir)
		}
		ensureImage := func(ctx context.Context, img string) error {
			return dispatchBuildEnsure(ctx, img, s.build.ProjectDir, "")
		}
		deps := &specexec.HostStepDeps{Exec: s.exec, ResolveImage: resolveImage, EnsureImage: ensureImage, DistroCfg: s.build.DistroCfg, Opts: opts}
		reply, rerr := s.invokeExternalStep(specexec.ContextWithHostStepDeps(ctx, deps), ClassStep, spec.PluginEmitStepWords[spec.StepKindExtract], req.GetStepJson())
		if rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = reply.ReverseOps
	case *spec.OpStep:
		// An act-verb OpStep (a `run: plugin: <verb>` whose builtin ProvisionActor shell
		// needs the in-proc registry). resolveProvisionScript is the SAME Op→act-shell seam
		// the build-emit path (deploykit.Generator.EmitTasks' `case "plugin"`) uses (R3). A NON-act OpStep
		// (mkdir/copy/write/link/setcap/download/cmd/plugin:command) is plugin-renderable and
		// must NOT arrive here — ok=false is a loud plugin-walk bug.
		script, ok := resolveProvisionScript(st.Op, st.Distros)
		if !ok {
			return &pb.HostStepReply{Error: "RunHostStep: OpStep verb is not act-capable (a plugin-renderable OpStep must be executed by the plugin via RunSystem/RunUser, not routed to RunHostStep)"}, nil
		}
		runErr := s.exec.RunUser(ctx, script, opts)
		if st.Scope() == spec.ScopeSystem {
			runErr = s.exec.RunSystem(ctx, script, opts)
		}
		if runErr != nil {
			return &pb.HostStepReply{Error: runErr.Error()}, nil
		}
		reverseOps = st.Reverse()
	case *spec.ExternalPluginStep:
		// A verb served by ANOTHER out-of-process plugin — the host stands up a SECOND
		// reverse channel on THAT plugin's broker (a nested reverse channel, delegating to
		// the SAME venue executor s.exec) and Invokes its ops.OpExecute, via the SAME
		// PLUGIN↔PLUGIN InvokeProvider leg (S4, R3) every other peer-invoke uses. The nested
		// plugin's teardown ReverseOps ride the reply.
		params, perr := marshalJSON(st.Op.PluginInput)
		if perr != nil {
			return &pb.HostStepReply{Error: fmt.Sprintf("external plugin step %q: marshal plugin_input: %v", st.Op.Plugin, perr)}, nil
		}
		reply, rerr := s.invokeExternalStep(ctx, ClassVerb, st.Op.Plugin, params)
		if rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = reply.ReverseOps
	case *spec.RebootStep:
		// A `reboot: true` layer. ONLY a rebootable venue (a VM guest — s.rebootable, set by
		// the vm deploy substrate) is rebooted: the host records the guest boot_id, fires the
		// reboot, and polls until sshd answers AND the boot_id changed (deterministic, not a
		// sleep — the SSHExecutor dials fresh each poll, so the post-reboot reconnect is
		// automatic). On a NON-rebootable venue (target:local host:local/remote) it skips +
		// notes — a plugin walk NEVER reboots the operator/remote host (the prior in-proc
		// LocalDeployTarget behaviour). RebootStep.Reverse() is empty either way.
		if !s.rebootable {
			fmt.Fprintf(os.Stderr, "charly: reboot requested by candy %q skipped on host venue (a plugin walk never reboots a non-VM venue)\n", st.CandyName)
			reverseOps = st.Reverse()
			break
		}
		if rerr := rebootVenueAndWait(ctx, s.exec, st.CandyName, opts); rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = st.Reverse()
	case *spec.ExternalStep:
		// An EXTERNAL (plugin-contributed) step kind (F3): "external:<word>". The host
		// dispatches it to its serving class:step plugin's ops.OpExecute over a nested reverse
		// channel (delegating to the SAME venue executor s.exec) — the generalization of the
		// ExternalPlugin arm above via the SAME shared invokeExternalStep dispatch (S4, R3),
		// but the provider is resolved by ClassStep and the params are the opaque Payload
		// verbatim. The plugin's dynamic teardown ReverseOps ride the reply (record-and-replay).
		reply, rerr := s.invokeExternalStep(ctx, ClassStep, st.Word, st.Payload)
		if rerr != nil {
			return &pb.HostStepReply{Error: rerr.Error()}, nil
		}
		reverseOps = reply.ReverseOps
	default:
		// Only the six host-engine step kinds route here. Every other (plugin-renderable)
		// kind the plugin EXECUTES itself via the RunSystem/RunUser/PutFile legs — reaching
		// RunHostStep with one is a plugin-walk bug.
		return &pb.HostStepReply{Error: fmt.Sprintf("RunHostStep: step kind %q is not a host-engine step (only Builder / LocalPkgInstall / SystemPackages / Extract / act-verb Op / ExternalPlugin / Reboot route through the host-engine channel; execute every other kind via RunSystem/RunUser/PutFile)", view.Kind)}, nil
	}

	revJSON, err := json.Marshal(reverseOps)
	if err != nil {
		return &pb.HostStepReply{Error: fmt.Sprintf("marshal reverse ops: %v", err)}, nil
	}
	return &pb.HostStepReply{ReverseOpsJson: revJSON}, nil
}

// invokeExternalStep is the shared ops.OpExecute dispatch RunHostStep's ExternalPluginStep and
// ExternalStep arms both use (S4, R3): it is the RunHostStep-local counterpart of the generic
// PLUGIN↔PLUGIN InvokeProvider leg (plugin_dispatch_reverse.go) — literally calls it, since
// RunHostStep already runs as a method on the SAME executorReverseServer InvokeProvider is
// served from, so no wire hop is needed. params carries the opaque ops.OpExecute payload (a
// verb-step's marshalled plugin_input, or an external step kind's Payload verbatim); the venue
// descriptor is always the zero spec.DeployVenue here (RunHostStep never threads a plan — the
// verb/step's own params already carry whatever scratch-location identity it needs). Decodes
// the reply into spec.DeployReply so the caller can fold its dynamic ReverseOps.
func (s *executorReverseServer) invokeExternalStep(ctx context.Context, class ProviderClass, word string, params []byte) (spec.DeployReply, error) {
	var zero spec.DeployReply
	env, err := marshalJSON(spec.DeployVenue{})
	if err != nil {
		return zero, fmt.Errorf("external step %q: marshal venue: %w", word, err)
	}
	res, err := s.InvokeProvider(ctx, &pb.InvokeProviderRequest{
		Class:      string(class),
		Reserved:   word,
		Op:         ops.OpExecute,
		ParamsJson: params,
		EnvJson:    env,
	})
	if err != nil {
		return zero, err
	}
	var reply spec.DeployReply
	if res != nil && len(res.GetResultJson()) > 0 {
		if err := json.Unmarshal(res.GetResultJson(), &reply); err != nil {
			return zero, fmt.Errorf("external step %q: decode reply: %w", word, err)
		}
	}
	return reply, nil
}

// rebootVenueAndWait reboots a charly-owned guest over the executor and waits for it to
// return, with the operator's readiness bounds. Needed by kernel-module candies (e.g.
// nvidia-open-dkms, k3s-kernel) whose kernel or module only loads on a fresh boot.
func rebootVenueAndWait(ctx context.Context, exec spec.DeployExecutor, candyName string, opts spec.EmitOpts) error {
	return rebootAndWait(ctx, exec, candyName, opts, loadedReadiness())
}

// rebootScheduleScript asks the guest's PID1 to reboot in two seconds. systemd owns the
// transient timer, so the reboot does not depend on the ssh session that requested it, and
// systemd-run exits non-zero when the request is refused — the caller sees that failure.
const rebootScheduleScript = "systemd-run --quiet --on-active=2 --timer-property=AccuracySec=100ms systemctl reboot"

// rebootAndWait is rebootVenueAndWait with explicit readiness bounds. It records the kernel
// boot_id, schedules the reboot, then waits in two phases, each deterministic on the boot_id:
//
//  1. went down — within the stop grace the old boot_id stops answering (the guest is going
//     down or rebooting) or a new one answers; otherwise the reboot did not start, and the
//     error says so instead of waiting out the whole cap;
//  2. came back — within the absolute cap the executor answers again with a NEW boot_id.
//
// Every failure names the phase and the last thing the guest answered (its boot_id, or the
// executor's error), so a guest that never rebooted and a guest that rebooted without coming
// back read differently.
func rebootAndWait(ctx context.Context, exec spec.DeployExecutor, candyName string, opts spec.EmitOpts, rr poll.ResolvedReadiness) error {
	if opts.DryRun {
		fmt.Fprintf(os.Stderr, "[dry-run] reboot guest (candy %s) and wait for it to return\n", candyName)
		return nil
	}
	venue := exec.Venue()
	oldBoot, _, _, err := exec.RunCapture(ctx, "cat /proc/sys/kernel/random/boot_id")
	oldBoot = strings.TrimSpace(oldBoot)
	if err != nil || oldBoot == "" {
		return fmt.Errorf("reboot of %s requested by candy %q: reading the boot_id before the reboot: %w", venue, candyName, errOrEmpty(err, "empty boot_id"))
	}

	fmt.Fprintf(os.Stderr, "reboot: requested by candy %q — rebooting guest %s and waiting for it to return\n", candyName, venue)
	if err := exec.RunSystem(ctx, rebootScheduleScript, opts); err != nil {
		return fmt.Errorf("reboot did not start on %s (candy %q): scheduling the reboot failed: %w", venue, candyName, err)
	}

	var last rebootProbe
	probe := func(actx context.Context) rebootProbe {
		out, _, _, rerr := exec.RunCapture(actx, "cat /proc/sys/kernel/random/boot_id")
		return rebootProbe{bootID: strings.TrimSpace(out), err: rerr}
	}

	down := rr.StopGate(fmt.Sprintf("reboot-down %s", venue))
	if err := poll.PollUntil(ctx, down, func(actx context.Context) (bool, float64, error) {
		last = probe(actx)
		return last.err != nil || last.bootID != oldBoot, 0, nil
	}); err != nil {
		return fmt.Errorf("reboot did not start on %s (candy %q): the guest still answers on its old boot_id %s after %s: %w", venue, candyName, oldBoot, down.AbsoluteCap, err)
	}

	back := rr.WaitCapped(fmt.Sprintf("reboot %s", venue), poll.PollRemote, 0)
	if err := poll.PollUntil(ctx, back, func(actx context.Context) (bool, float64, error) {
		last = probe(actx)
		return last.err == nil && last.bootID != "" && last.bootID != oldBoot, 0, nil
	}); err != nil {
		return fmt.Errorf("guest %s did not return after reboot requested by candy %q within %s (last answer: %s): %w", venue, candyName, back.AbsoluteCap, last, err)
	}
	fmt.Fprintf(os.Stderr, "reboot: guest %s is back up (boot_id=%s)\n", venue, last.bootID)
	return nil
}

// rebootProbe is one boot_id read during a reboot wait: the id the guest answered, or the
// executor's error when it did not answer.
type rebootProbe struct {
	bootID string
	err    error
}

func (p rebootProbe) String() string {
	switch {
	case p.err != nil:
		return "no answer: " + p.err.Error()
	case p.bootID == "":
		return "an empty boot_id"
	default:
		return "boot_id " + p.bootID
	}
}

// errOrEmpty is err, or a plain error naming what was empty when err is nil.
func errOrEmpty(err error, empty string) error {
	if err != nil {
		return err
	}
	return errors.New(empty)
}

// errString is err.Error() or "" — the reverse-channel convention (the RPC succeeds; the
// venue-op failure rides the reply's error field, like runReply).
func errString(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

// decodeReverseEmitOpts decodes the JSON EmitOpts carried in a RunRequest; an empty
// payload yields the zero EmitOpts (the common "no options" call).
func decodeReverseEmitOpts(b []byte) spec.EmitOpts {
	var o spec.EmitOpts
	if len(b) > 0 {
		_ = json.Unmarshal(b, &o)
	}
	return o
}

// runReply maps a DeployExecutor error onto a RunReply — the gRPC call itself
// succeeds; the script's error (if any) travels in the reply so the plugin sees the
// same string the in-proc executor would have returned.
func runReply(err error) (*pb.RunReply, error) {
	if err != nil {
		return &pb.RunReply{Error: err.Error()}, nil
	}
	return &pb.RunReply{}, nil
}
