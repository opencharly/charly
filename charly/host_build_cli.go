package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/opencharly/spec/spec"
)

// host_build_cli.go — the generic "cli" F10 host-builder (M4). A lifecycle plugin
// (candy/plugin-deploy-pod / -vm), running ON the host but out-of-process, asks the host to run a
// `charly <argv>` subcommand via Executor.HostBuild("cli", spec.CliRequest{...}). The handler runs
// in the CHARLY process (os.Args[0] IS charly, which owns the terminal), so Capture=false inherits
// the host's stdin/stdout/stderr (the interactive legs: charly shell, logs -f — the "exec lane for
// TTY" doctrine inverted) and Capture=true captures stdout (short results the plugin parses). It is
// the lifecycle counterpart of the "overlay"/"image"/"plugin-binary" host-builders — a generic
// action noun, NOT a provider WORD (the F11 uniform-API gate forbids one). It replaces the in-core
// subprocess plumbing (run_subcommand.go) the compiled-in pod/vm lifecycles used before M4.
const cliBuilderKind = "cli"

// hostBuildCli runs a `charly <argv>` subcommand host-side and returns the CliReply. A non-zero exit
// rides CliReply.Error unless BestEffort. The context carries this call's plugin-activity clock
// (plugin_activity.go): while the child runs, runCliSubcommand heartbeats it, so the enclosing
// plugin call is seen as progressing for the child's whole (possibly ~13min) duration. The child
// runs under the call's context (D-PROTO-8): a deadline the caller declared ends it, and the
// call answers `deadline`; a cancelled call ends it too, answering `cancelled`. A call that
// carries no deadline (an interactive leg: the host TTY owns its lifetime) is bounded by nothing
// here, because none is declared for it.
func hostBuildCli(ctx context.Context, req spec.CliRequest, _ buildEngineContext) (spec.CliReply, error) {
	executable, err := os.Executable()
	if err != nil {
		return spec.CliReply{ExitCode: -1, Error: fmt.Sprintf("resolve charly executable: %v", err)}, nil
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return spec.CliReply{ExitCode: -1, Error: fmt.Sprintf("resolve absolute charly executable path: %v", err)}, nil
	}
	return runCliSubcommand(ctx, executable, req), nil
}

// mergedChildEnv returns the child environment: the host's own environment with
// req.Env merged OVER it (a per-call key REPLACES the inherited value for the same
// key). Returns nil when the request carries no env, so os/exec inherits the host
// environment unchanged (byte-identical to the pre-env behavior). A nil req.Env map
// and an empty map are both no-ops.
func mergedChildEnv(extra map[string]string) []string {
	if len(extra) == 0 {
		return nil
	}
	base := os.Environ()
	// Index the inherited entries by key so a per-call key overrides in place
	// (preserving order) rather than appending a duplicate.
	idx := make(map[string]int, len(base))
	for i, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			idx[k] = i
		}
	}
	for k, v := range extra {
		entry := k + "=" + v
		if i, ok := idx[k]; ok {
			base[i] = entry
		} else {
			base = append(base, entry)
		}
	}
	return base
}

// callGrace is the cancellation grace D-PROTO-8 declares for a call (`#CallHeader.grace`, default
// `10s`: the stop timeout podman gives a container). The CliRequest wire carries no grace of its
// own, so every call of this seam takes the declared default.
const callGrace = 10 * time.Second

func runCliSubcommand(ctx context.Context, executable string, req spec.CliRequest) spec.CliReply {
	return runCliSubcommandWithIO(ctx, executable, req, callGrace, os.Stdout, os.Stderr)
}

// runCliSubcommandWithIO is runCliSubcommand with the cancellation grace and the host-side
// streams injected, so the cancellation sequence and the best-effort stderr policy below are
// testable without a 10-second wait or a mutated os.Stderr.
func runCliSubcommandWithIO(ctx context.Context, executable string, req spec.CliRequest, grace time.Duration, hostStdout, hostStderr io.Writer) spec.CliReply {
	cmd := exec.CommandContext(ctx, executable, req.Argv...)
	stop := stopChild(cmd, ctx, grace)
	// A caller that runs a subcommand on behalf of an IMPORTED project passes that project's root
	// here, because the child must read THAT project while this process stands in the importer's
	// (opencharly/charly#819: a `kind: local` bed invoked qualified from the umbrella ran
	// `charly task list` against the umbrella and asserted vacuously). Empty inherits the caller's
	// cwd, which is the pre-#819 behaviour for every existing caller.
	if req.Dir != "" {
		cmd.Dir = req.Dir
	}
	cmd.Stdin = os.Stdin
	// Merge the request's per-call env over the inherited environment: this is the
	// placement-invariant carrier for isolation vars (CHARLY_REPO_OVERRIDE /
	// CHARLY_DEPLOY_CONFIG / CHARLY_PREEMPT_LEASE) the caller would otherwise have
	// to os.Setenv into its OWN process — which only works when caller and child
	// share a process (compiled-in). Passing them here makes the child receive them
	// identically whether the caller is compiled-in or runtime-loaded.
	cmd.Env = mergedChildEnv(req.Env)
	// The host CHILD being alive IS forward progress for the enclosing plugin call:
	// a lifecycle rebuild runs a full unattended OS install here (~13min), and the
	// idle guard must see it as progress for its whole duration, else a legitimate
	// long install is killed as if wedged. Start the heartbeat before Run, stop it
	// after Run returns (the child is gone). The clock rides the invoke ctx.
	stopHeartbeat := startPluginActivityHeartbeat(pluginActivityFrom(ctx))
	defer stopHeartbeat()

	var stdoutOnly bytes.Buffer
	var combined *combinedLineCapture
	switch {
	case req.Capture && req.Combined:
		// MERGE stderr into the captured text — a `charly check …` child writes its results to
		// STDERR, so the check-bed plugin's per-step .log needs the combined stream to match the
		// pre-relocation core runCapture (which captured combined output). Each stream gets its
		// OWN writer so os/exec gives the child two distinct pipes; combinedLineCapture reunites
		// them a whole line at a time. Handing ONE writer to both fields instead would make
		// exec's interfaceEqual(Stderr, Stdout) fire and dup a SINGLE pipe onto the child's fd 1
		// and fd 2 — every process in the subtree then writes to one fd with no line discipline,
		// and a partial line from one stream splices into the middle of the other's.
		combined = &combinedLineCapture{}
		cmd.Stdout, cmd.Stderr = combined.stream(), combined.stream()
	case req.Capture:
		cmd.Stdout, cmd.Stderr = &stdoutOnly, hostStderr
	default:
		// A BEST-EFFORT call has already declined the child's exit status (cliExitResult returns
		// no error), so the child's failure text must not print as the ENCLOSING command's
		// failure. The deploy:pod rebuild pre-stop is this caller: it runs `charly stop <name>`
		// best-effort before re-configuring, and a target that was never started makes that stop
		// exit 1 with "no such container" — inheriting stderr made `charly update` print a
		// `charly: error:` line for a condition it deliberately tolerates. Scope is exactly the
		// non-capturing best-effort lane: an ordinary `charly stop` (or any non-best-effort cli
		// call) still prints its error, and the pre-stop's exit code still rides reply.ExitCode.
		stderr := hostStderr
		if req.BestEffort {
			stderr = io.Discard
		}
		cmd.Stdout, cmd.Stderr = hostStdout, stderr
	}

	err := stop.run()

	var reply spec.CliReply
	switch {
	case combined != nil:
		// Safe only here: Run→Wait→awaitGoroutines has joined every copier goroutine, so no
		// stream writer can still be running when the trailing partial lines are flushed.
		reply.Stdout = combined.Text()
	case req.Capture:
		reply.Stdout = stdoutOnly.String()
	}
	reply.ExitCode, reply.Error = cliExitResult(err, req.BestEffort)
	if ctxErr := ctx.Err(); ctxErr != nil && err != nil {
		reply.ExitCode, reply.Error = -1, cliContextResult(ctx, ctxErr, req.Argv)
	}
	return reply
}

// killProcessGroup signals a process group; a test substitutes it to observe the signals the
// cancellation sequence sends.
var killProcessGroup = func(pgid int, sig syscall.Signal) error { return syscall.Kill(-pgid, sig) }

// childStop is the D-PROTO-8 cancellation sequence for one child: when the call's context ends,
// the child is asked to stop (SIGTERM), gets the call's grace, and whatever is left is then ended
// (SIGKILL). WaitDelay is the same grace, so a descendant that escaped the kill — a sudo'd podman
// runs in a session of its own — and still holds the child's output pipes cannot keep the call
// open: os/exec closes the pipes once the grace has passed, and the call returns by its deadline
// plus its grace.
//
// A call with a deadline runs its child in its own process group, and the sequence addresses that
// whole group, so a `charly check run` and the builds it starts are asked to stop together; sudo
// relays the SIGTERM to the command it runs. The group's id is the child's pid. The child is not
// reaped until the sequence is over: an exited, unreaped child keeps its pid, so no signal of the
// sequence can reach a process that later receives that id. When the child exits and members of
// its group are left, the sequence waits out the grace and sends them SIGKILL; when none is left,
// it ends without one.
//
// An interactive call keeps the host's process group, which its terminal job control needs, so
// the sequence addresses the child alone.
type childStop struct {
	cmd    *exec.Cmd
	group  bool
	killed chan struct{} // closed once the SIGKILL is sent

	mu    sync.Mutex
	timer *time.Timer // the grace, armed by the cancellation
	ended bool        // no signal is sent once set
}

// stopChild arms the cancellation sequence on cmd; run starts and waits for cmd under it.
func stopChild(cmd *exec.Cmd, ctx context.Context, grace time.Duration) *childStop {
	s := &childStop{cmd: cmd, killed: make(chan struct{})}
	if _, bounded := ctx.Deadline(); bounded {
		s.group = true
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	cmd.Cancel = func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ended {
			return nil
		}
		s.timer = time.AfterFunc(grace, s.kill)
		return s.signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = grace
	return s
}

// run starts the child and waits for it to exit without reaping it, so its pid — the group's
// id — stays its own. A cancelled child whose group still has members waits out the grace for
// the SIGKILL; otherwise the pending grace is dropped. The sequence then ends, and cmd.Wait
// reaps the child and collects its output.
func (s *childStop) run() error {
	if err := s.cmd.Start(); err != nil {
		return err
	}
	if err := waitExitedUnreaped(s.cmd.Process.Pid); err != nil {
		return errors.Join(fmt.Errorf("wait for charly child %d: %w", s.cmd.Process.Pid, err), s.cmd.Wait())
	}
	s.mu.Lock()
	if s.timer != nil && !s.ended && s.group && groupHasOtherMembers(s.cmd.Process.Pid) {
		s.mu.Unlock()
		<-s.killed
		s.mu.Lock()
	} else if s.timer != nil {
		s.timer.Stop()
	}
	s.ended = true
	s.mu.Unlock()
	return s.cmd.Wait()
}

// waitExitedUnreaped blocks until process pid exits and leaves it unreaped (waitid with WNOWAIT),
// so its pid stays allocated until cmd.Wait reaps it.
func waitExitedUnreaped(pid int) error {
	const pPID = 1     // idtype P_PID
	var info [128]byte // siginfo_t
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info[0])), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if errno == 0 {
			return nil
		}
		if errno != syscall.EINTR {
			return errno
		}
	}
}

// kill is the end of the grace: it sends SIGKILL to whatever is left and ends the sequence.
func (s *childStop) kill() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if err := s.signal(syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		fmt.Fprintf(os.Stderr, "charly: end the process group of charly child %d: %v\n", s.cmd.Process.Pid, err)
	}
	s.ended = true
	close(s.killed)
}

// signal sends sig to the child's group, or to the child alone for an interactive call. Callers
// hold s.mu, and the child is not yet reaped.
func (s *childStop) signal(sig syscall.Signal) error {
	if s.group {
		return killProcessGroup(s.cmd.Process.Pid, sig)
	}
	return s.cmd.Process.Signal(sig)
}

// groupHasOtherMembers reports whether a process other than the group's leader still belongs to
// process group pgid. The leader is exited and unreaped, so pgid still names this group. A process
// table that cannot be listed counts as members left, so the sequence keeps its SIGKILL.
func groupHasOtherMembers(pgid int) bool {
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return true
	}
	leader := strconv.Itoa(pgid)
	for _, path := range stats {
		data, err := os.ReadFile(path)
		if err != nil {
			continue // the process ended while the table was read
		}
		// stat is "pid (comm) state ppid pgrp …"; comm may hold spaces and parentheses.
		end := bytes.LastIndexByte(data, ')')
		pid, _, found := strings.Cut(string(data), " ")
		if end < 0 || !found {
			continue
		}
		fields := strings.Fields(string(data[end+1:]))
		if len(fields) >= 3 && fields[2] == leader && pid != leader {
			return true
		}
	}
	return false
}

// cliContextResult is the D-PROTO-8 answer of a child the call's context ended: `deadline` when
// its declared deadline passed, `cancelled` otherwise. It names the subcommand and, for a
// deadline, the deadline it carries, so the caller's failure is never a bare kill signal.
func cliContextResult(ctx context.Context, ctxErr error, argv []string) string {
	cmd := "charly " + strings.Join(argv, " ")
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		if dl, ok := ctx.Deadline(); ok {
			return fmt.Sprintf("deadline: %s did not finish by its deadline %s", cmd, dl.Format(time.RFC3339))
		}
		return fmt.Sprintf("deadline: %s did not finish by its deadline", cmd)
	}
	return fmt.Sprintf("cancelled: %s was cancelled", cmd)
}

// combinedLineCapture merges a child's stdout and stderr into ONE captured text while keeping
// every LINE intact, so the result can be analysed line-by-line (the check-bed .log files are
// scanned for warning/error lines, and a spliced line both invents a phantom warning and hides a
// real one). Each stream is handed its own stream() writer, which holds back a trailing partial
// line until its newline arrives; only whole lines reach the shared buffer, under the mutex.
//
// Ordering: within EITHER stream, order is exact. ACROSS the two streams, lines land in the order
// they were completed by the two copier goroutines — near-chronological, but two lines emitted at
// nearly the same instant on different streams may swap. That skew is the unavoidable price of
// splitting the fds; the original single-fd wiring kept exact kernel write order but paid for it
// with lines that were not lines.
type combinedLineCapture struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	streams []*streamLineWriter
}

// stream returns a fresh io.Writer for one of the child's output streams. Every call MUST return
// a DISTINCT pointer: two equal writers would collapse back to one shared child fd (see the
// interfaceEqual note in runCliSubcommand).
func (c *combinedLineCapture) stream() *streamLineWriter {
	w := &streamLineWriter{sink: c}
	c.streams = append(c.streams, w)
	return w
}

// emit appends one complete line (newline included) to the shared buffer.
func (c *combinedLineCapture) emit(line []byte) {
	c.mu.Lock()
	c.buf.Write(line)
	c.mu.Unlock()
}

// Text flushes each stream's held-back trailing partial line and returns the merged output. Call
// it only after the child has been waited for — a stream writer must not be running concurrently.
func (c *combinedLineCapture) Text() string {
	for _, w := range c.streams {
		w.flushPartial()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// streamLineWriter is the per-stream io.Writer. os/exec's copier goroutine hands it arbitrary
// chunks that routinely end mid-line, so it buffers the tail and forwards only complete lines.
// Exactly one goroutine writes to a given streamLineWriter, so pending needs no lock of its own.
type streamLineWriter struct {
	sink    *combinedLineCapture
	pending []byte
}

func (w *streamLineWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		nl := bytes.IndexByte(w.pending, '\n')
		if nl < 0 {
			break
		}
		w.sink.emit(w.pending[:nl+1])
		w.pending = w.pending[nl+1:]
	}
	return len(p), nil
}

// flushPartial emits a final line that the child never terminated with a newline.
func (w *streamLineWriter) flushPartial() {
	if len(w.pending) == 0 {
		return
	}
	w.sink.emit(w.pending)
	w.pending = nil
}

// cliExitResult maps an exec error to (exitCode, errString): clean → (0, ""); non-zero exit →
// (code, "" if bestEffort else a message); a spawn failure → (-1, message).
func cliExitResult(err error, bestEffort bool) (int, string) {
	if err == nil {
		return 0, ""
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if bestEffort {
			return ee.ExitCode(), ""
		}
		return ee.ExitCode(), fmt.Sprintf("charly subcommand exited %d", ee.ExitCode())
	}
	return -1, err.Error()
}

// Register the cli host-builder on the F10 HostBuild seam at package-var init (before any init(),
// like the substrate/preresolver registries + the overlay/image builders).
var _ = func() bool {
	registerHostBuilder(cliBuilderKind, typedHostBuilder(cliBuilderKind, hostBuildCli))
	return true
}()
