package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

func TestRunCliSubcommandAbsoluteExecutableSurvivesChdir(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "charly-helper")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nprintf 'nested:%s' \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(t.TempDir())
	reply := runCliSubcommand(context.Background(), executable, spec.CliRequest{Argv: []string{"ok"}, Capture: true, Combined: true})
	if reply.ExitCode != 0 || reply.Error != "" || reply.Stdout != "nested:ok" {
		t.Fatalf("runCliSubcommand() = %#v", reply)
	}
}

func TestRunCliSubcommandPreservesSpawnError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-charly")
	reply := runCliSubcommand(context.Background(), missing, spec.CliRequest{Capture: true, Combined: true})
	if reply.ExitCode != -1 {
		t.Fatalf("ExitCode = %d, want -1", reply.ExitCode)
	}
	if !strings.Contains(reply.Error, "missing-charly") || !strings.Contains(reply.Error, "no such file") {
		t.Fatalf("Error = %q, want executable path and OS error", reply.Error)
	}
}

// writeShellHelper drops a /bin/sh script that stands in for the nested `charly` binary, so a test
// can drive runCliSubcommand's capture wiring with an exactly-known stdout/stderr write sequence.
func writeShellHelper(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "charly-helper")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func capturedLines(t *testing.T, reply spec.CliReply) []string {
	t.Helper()
	if reply.ExitCode != 0 || reply.Error != "" {
		t.Fatalf("helper failed: %#v", reply)
	}
	return strings.Split(strings.TrimSuffix(reply.Stdout, "\n"), "\n")
}

// A combined capture must stay LINE-reliable: the check-bed .log files it produces are scanned
// line-by-line for warnings, so a stderr fragment must never be spliced into the middle of a
// stdout line. The helper writes a PARTIAL stdout line, then a whole stderr line, then finishes
// the stdout line — the exact shape that produced a phantom warning in a real build log.
//
// Wiring one *bytes.Buffer to both cmd.Stdout and cmd.Stderr fails this deterministically: exec's
// interfaceEqual collapses them onto a single child fd, yielding the two lines
// "Starting full system upgradewarning: config file changed" and "..." — the real warning line is
// gone and a phantom one has taken its place.
func TestRunCliSubcommandCombinedKeepsLinesIntact(t *testing.T) {
	helper := writeShellHelper(t, `printf 'Starting full system upgrade' >&1
printf 'warning: config file changed\n' >&2
printf '...\n' >&1`)

	reply := runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true, Combined: true})
	got := capturedLines(t, reply)

	want := []string{"Starting full system upgrade...", "warning: config file changed"}
	sorted := slices.Clone(got)
	slices.Sort(sorted)
	if !slices.Equal(sorted, want) {
		t.Fatalf("captured lines = %q, want the two intact lines %q (in either order)\nraw: %q",
			got, want, reply.Stdout)
	}
	// The property the project actually gates on: a warning line is countable as a whole line.
	if !slices.Contains(got, "warning: config file changed") {
		t.Fatalf("no intact warning line in %q", got)
	}
}

// Splitting the fds must not reorder a single stream: within stdout (and within stderr) the
// captured order is exactly the emission order.
func TestRunCliSubcommandCombinedPreservesPerStreamOrder(t *testing.T) {
	helper := writeShellHelper(t, `i=1
while [ $i -le 40 ]; do printf 'out-%s\n' "$i" >&1; printf 'err-%s\n' "$i" >&2; i=$((i+1)); done`)

	reply := runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true, Combined: true})
	got := capturedLines(t, reply)

	var out, errs []string
	for _, line := range got {
		switch {
		case strings.HasPrefix(line, "out-"):
			out = append(out, line)
		case strings.HasPrefix(line, "err-"):
			errs = append(errs, line)
		default:
			t.Fatalf("spliced line %q in %q", line, got)
		}
	}
	for i := range 40 {
		if want := fmt.Sprintf("out-%d", i+1); out[i] != want {
			t.Fatalf("stdout[%d] = %q, want %q", i, out[i], want)
		}
		if want := fmt.Sprintf("err-%d", i+1); errs[i] != want {
			t.Fatalf("stderr[%d] = %q, want %q", i, errs[i], want)
		}
	}
}

// Two genuinely concurrent writers, each emitting many lines in small pieces, is the shape that
// corrupts a real build log (a process inside the container and the engine around it). Every
// captured line must still be whole.
func TestRunCliSubcommandCombinedSurvivesConcurrentWriters(t *testing.T) {
	helper := writeShellHelper(t, `( i=1; while [ $i -le 60 ]; do printf 'out-'; printf '%s\n' "$i"; i=$((i+1)); done ) >&1 &
( i=1; while [ $i -le 60 ]; do printf 'err-' >&2; printf '%s\n' "$i" >&2; i=$((i+1)); done ) &
wait`)

	reply := runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true, Combined: true})
	got := capturedLines(t, reply)

	intact := regexp.MustCompile(`^(out|err)-\d+$`)
	for _, line := range got {
		if !intact.MatchString(line) {
			t.Fatalf("spliced line %q among %d captured lines", line, len(got))
		}
	}
	if len(got) != 120 {
		t.Fatalf("captured %d lines, want 120", len(got))
	}
}

// Combined=false keeps stderr on the host's stderr rather than folding it into the reply, so the
// non-combined leg must capture stdout ALONE.
func TestRunCliSubcommandNonCombinedCapturesStdoutOnly(t *testing.T) {
	helper := writeShellHelper(t, `printf 'to-stdout\n' >&1
printf 'to-stderr\n' >&2`)

	reply := runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true})
	if reply.ExitCode != 0 || reply.Error != "" {
		t.Fatalf("helper failed: %#v", reply)
	}
	if reply.Stdout != "to-stdout\n" {
		t.Fatalf("Stdout = %q, want only the stdout line", reply.Stdout)
	}
}

// TestMergedChildEnv_OverridesAndInherits pins the per-call env merge: a req key
// REPLACES the inherited value in place (no duplicate); an absent req key leaves
// the inherited value; an empty req env returns nil (inherit the host env
// unchanged, byte-identical to the pre-env behavior).
func TestMergedChildEnv_OverridesAndInherits(t *testing.T) {
	t.Setenv("MERGED_TEST_KEEP", "orig")
	t.Setenv("MERGED_TEST_OVR", "old")

	got := mergedChildEnv(map[string]string{"MERGED_TEST_OVR": "new", "MERGED_TEST_ADD": "added"})
	vals := map[string]int{}
	for _, kv := range got {
		k := kv[:strings.IndexByte(kv, '=')]
		vals[k]++
		if k == "MERGED_TEST_OVR" && kv != "MERGED_TEST_OVR=new" {
			t.Fatalf("override did not win: %q", kv)
		}
	}
	if vals["MERGED_TEST_OVR"] != 1 {
		t.Fatalf("override produced %d entries for MERGED_TEST_OVR, want 1 (in-place)", vals["MERGED_TEST_OVR"])
	}
	if vals["MERGED_TEST_KEEP"] != 1 {
		t.Fatalf("inherited var lost (MERGED_TEST_KEEP not present once)")
	}
	if vals["MERGED_TEST_ADD"] != 1 {
		t.Fatalf("added var missing")
	}

	if mergedChildEnv(nil) != nil {
		t.Fatal("empty env must return nil (inherit host env unchanged)")
	}
}

// TestRunCliSubcommandHonoursRequestDir is the regression for opencharly/charly#819: a caller
// running a subcommand on behalf of an IMPORTED project passes that project's root, so the child
// reads THAT project instead of inheriting this process's cwd. Without the fix the child reports
// the caller's directory — which is exactly how a qualified check bed asserted vacuously against
// the importer's project.
func TestRunCliSubcommandHonoursRequestDir(t *testing.T) {
	helper := writeShellHelper(t, "pwd -P")
	want, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(caller) // the caller stands in the importer's project

	reply := runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true, Combined: true, Dir: want})
	if reply.ExitCode != 0 || reply.Error != "" {
		t.Fatalf("runCliSubcommand() = %#v", reply)
	}
	if got := strings.TrimSpace(reply.Stdout); got != want {
		t.Fatalf("child cwd = %q, want the request's Dir %q — the child inherited the caller's cwd", got, want)
	}

	// An empty Dir keeps the caller's cwd: the pre-#819 behaviour every existing caller relies on.
	reply = runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true, Combined: true})
	if reply.ExitCode != 0 || reply.Error != "" {
		t.Fatalf("empty Dir: runCliSubcommand() = %#v", reply)
	}
	if got := strings.TrimSpace(reply.Stdout); got != caller {
		t.Fatalf("empty Dir: child cwd = %q, want the caller's cwd %q", got, caller)
	}
}

// TestRunCliSubcommandBestEffortSuppressesChildError pins the deploy:pod rebuild pre-stop contract:
// `charly update` runs `charly stop <name>` best-effort before re-configuring, and a target that
// was never started makes that stop exit 1 with "no such container". A best-effort call has
// already declined the failure (cliExitResult returns no error), so its stderr must not print as
// the ENCLOSING command's `charly: error:` — while a non-best-effort call must keep it. Without
// the fix the child inherits the host's stderr and the first assertion fails.
func TestRunCliSubcommandBestEffortSuppressesChildError(t *testing.T) {
	helper := writeShellHelper(t, "printf 'no such container\\n' >&2; exit 1")

	var out, errs strings.Builder
	reply := runCliSubcommandWithIO(context.Background(), helper,
		spec.CliRequest{Argv: []string{"stop", "tagproof"}, BestEffort: true}, proc.CallGrace, &out, &errs)
	if reply.ExitCode != 1 || reply.Error != "" {
		t.Fatalf("best-effort reply = %#v, want exit 1 and no error", reply)
	}
	if errs.Len() != 0 {
		t.Fatalf("best-effort child stderr leaked to the host: %q", errs.String())
	}

	var out2, errs2 strings.Builder
	reply = runCliSubcommandWithIO(context.Background(), helper,
		spec.CliRequest{Argv: []string{"stop", "tagproof"}}, proc.CallGrace, &out2, &errs2)
	if reply.ExitCode != 1 || !strings.Contains(reply.Error, "exited 1") {
		t.Fatalf("non-best-effort reply = %#v, want exit 1 and an error", reply)
	}
	if !strings.Contains(errs2.String(), "no such container") {
		t.Fatalf("non-best-effort child stderr was suppressed: %q", errs2.String())
	}
}

// D-PROTO-8: a call with a deadline ends its child at that deadline — the child's whole process
// group, so a grandchild cannot keep the call open — and answers `deadline`. The grandchild
// ignores SIGTERM and holds none of the call's streams, so the child exits at once and only the
// SIGKILL at the end of the grace ends the grandchild.
func TestRunCliSubcommandEndsTheChildAtTheCallDeadline(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "grandchild-alive")
	helper := writeShellHelper(t, fmt.Sprintf("(trap '' TERM; sleep 3; touch %q) >/dev/null 2>&1 & sleep 30", marker))
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	reply := runCliSubcommandWithIO(ctx, helper, spec.CliRequest{Argv: []string{"check", "run", "check-base"}, Capture: true, Combined: true}, time.Second, os.Stdout, os.Stderr)
	took := time.Since(start)

	if took > 5*time.Second {
		t.Fatalf("the call returned after %s; the child outlived its 500ms deadline", took)
	}
	if reply.ExitCode != -1 || !strings.HasPrefix(reply.Error, "deadline: charly check run check-base did not finish by its deadline") {
		t.Fatalf("reply = %#v, want exit -1 and a `deadline` answer naming the subcommand", reply)
	}
	// The grandchild is in the child's process group, so the SIGKILL after the grace ends it too.
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a grandchild outlived the call's deadline and grace")
	}
}

// D-PROTO-8, sudo's shape: the child relays SIGTERM to a command it runs in a session of its own
// (sudo runs its command on a pty, so a signal to the child's process group never reaches that
// command). The call asks the child to stop before it ends it, so the relayed SIGTERM stops the
// command, and the call returns well inside its deadline plus its grace. An immediate SIGKILL
// ends the relay before it relays anything: the command keeps running, holds the call's output
// pipes, and the call waits for the command's own end.
func TestRunCliSubcommandAsksAnEscapedCommandToStop(t *testing.T) {
	stopped := filepath.Join(t.TempDir(), "command-stopped")
	helper := writeShellHelper(t, fmt.Sprintf(`setsid sh -c 'trap "kill \$s; touch %s; exit 0" TERM; sleep 20 & s=$!; wait' &
kid=$!
trap 'kill -TERM $kid; wait $kid; exit 143' TERM
wait $kid`, stopped))
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	reply := runCliSubcommandWithIO(ctx, helper, spec.CliRequest{Argv: []string{"vm", "build", "x"}, Capture: true, Combined: true}, 2*time.Second, os.Stdout, os.Stderr)
	took := time.Since(start)

	if took > 2500*time.Millisecond {
		t.Fatalf("the call returned after %s, past its 500ms deadline plus its 2s grace", took)
	}
	if !strings.HasPrefix(reply.Error, "deadline: charly vm build x did not finish by its deadline") {
		t.Fatalf("reply = %#v, want a `deadline` answer", reply)
	}
	if _, err := os.Stat(stopped); err != nil {
		t.Fatalf("the escaped command was never asked to stop: %v", err)
	}
}

// D-PROTO-8: nothing the work leaves behind holds the call past its deadline plus its grace. The
// escaped command here ignores SIGTERM and holds the call's output pipes; the call still returns
// once the grace has passed, because the pipes are closed then.
func TestRunCliSubcommandReturnsByTheDeadlinePlusTheGrace(t *testing.T) {
	helper := writeShellHelper(t, "setsid sh -c \"trap '' TERM; sleep 8\" & sleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	reply := runCliSubcommandWithIO(ctx, helper, spec.CliRequest{Argv: []string{"vm", "build", "x"}, Capture: true, Combined: true}, time.Second, os.Stdout, os.Stderr)
	took := time.Since(start)

	if took < time.Second || took > 2500*time.Millisecond {
		t.Fatalf("the call returned after %s, want its 500ms deadline plus its 1s grace", took)
	}
	if !strings.HasPrefix(reply.Error, "deadline: charly vm build x did not finish by its deadline") {
		t.Fatalf("reply = %#v, want a `deadline` answer", reply)
	}
}

// A cancelled call ends its child and answers `cancelled`. The helper execs its sleeper so the
// sleeper IS the child.
func TestRunCliSubcommandEndsTheChildWhenTheCallIsCancelled(t *testing.T) {
	helper := writeShellHelper(t, "exec sleep 30")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	reply := runCliSubcommand(ctx, helper, spec.CliRequest{Argv: []string{"shell", "web"}, Capture: true})
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the call returned after %s; the child outlived the cancellation", took)
	}
	if reply.ExitCode != -1 || reply.Error != "cancelled: charly shell web was cancelled" {
		t.Fatalf("reply = %#v, want exit -1 and a `cancelled` answer", reply)
	}
}

// A call with no deadline is not bounded by the seam: the child runs to its own end.
func TestRunCliSubcommandWithoutADeadlineRunsToCompletion(t *testing.T) {
	helper := writeShellHelper(t, "sleep 1; printf done")
	reply := runCliSubcommand(context.Background(), helper, spec.CliRequest{Capture: true})
	if reply.ExitCode != 0 || reply.Error != "" || reply.Stdout != "done" {
		t.Fatalf("reply = %#v, want the child's own result", reply)
	}
}

// helperForegroundEnv is the environment of the helper process the foreground test starts under
// script(1). The helper only hands a terminal to a shell script and reads no plugin schema, so
// it skips TestMain's builtin plugin load: that load is seconds on an idle host and grows with
// host load, which is what pushed the helper past a fixed deadline on a loaded CI runner
// (opencharly/charly#1661).
func helperForegroundEnv() []string {
	return append(os.Environ(),
		"CHARLY_CLI_FOREGROUND_HELPER=1",
		"CHARLY_TEST_SKIP_BUILTIN_GATE=1",
	)
}

// helperForegroundCommand is the one re-exec under script(1) every use shares: the test binary
// running only the helper arm, under the helper environment, reading "hello" from the terminal.
func helperForegroundCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "script", "-qec",
		os.Args[0]+" -test.run '^TestRunCliSubcommandHandsTheForegroundTerminalToTheChild$' -test.v", "/dev/null")
	cmd.Env = helperForegroundEnv()
	cmd.Stdin = strings.NewReader("hello\n")
	return cmd
}

// helperForegroundRun runs the helper once under ctx and returns its output (carriage returns
// removed) and the error; a deadline kill names whether the helper ever started, so a red run
// says how far it got.
func helperForegroundRun(ctx context.Context) (string, error) {
	out, err := helperForegroundCommand(ctx).CombinedOutput()
	got := strings.ReplaceAll(string(out), "\r", "")
	if err != nil {
		progress := "the helper printed nothing"
		if strings.Contains(got, "=== RUN") {
			progress = "the helper started its test"
		}
		return got, fmt.Errorf("%w (%s)", err, progress)
	}
	return got, nil
}

// helperForegroundWindow measures the helper path on this host — three healthy samples under
// script(1) — and returns the slowest plus a named margin: four times the slowest, at least five
// seconds. A constant window is what failed on a loaded runner (opencharly/charly#1661); this is
// the rule the go skill states under "When it goes wrong": a timing test that reds only on a
// loaded runner sizes its window to the host, never a constant raised until green.
func helperForegroundWindow(t *testing.T) time.Duration {
	t.Helper()
	const (
		samples = 3
		margin  = 4
		floor   = 5 * time.Second
	)
	slowest := time.Duration(0)
	for i := range samples {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		start := time.Now()
		got, err := helperForegroundRun(ctx)
		took := time.Since(start)
		cancel()
		if err != nil {
			t.Fatalf("healthy sample %d failed after %s: %v\n%s", i+1, took, err, got)
		}
		if !strings.Contains(got, "got=hello") || !strings.Contains(got, `exit=0 error=""`) {
			t.Fatalf("healthy sample %d: the helper did not answer got=hello exit=0\n%s", i+1, got)
		}
		t.Logf("healthy sample %d: %s", i+1, took)
		slowest = max(slowest, took)
	}
	window := max(slowest*margin, floor)
	t.Logf("window: %s (slowest %s x %d, floor %s)", window, slowest, margin, floor)
	return window
}

// A call whose stdin is the host's foreground terminal hands its child the terminal: a child that
// reads the terminal from a background process group would be stopped by SIGTTIN. The helper runs
// under script(1), which gives it a controlling terminal, and the child reads one line from it.
func TestRunCliSubcommandHandsTheForegroundTerminalToTheChild(t *testing.T) {
	if os.Getenv("CHARLY_CLI_FOREGROUND_HELPER") == "1" {
		if d := os.Getenv("CHARLY_CLI_FOREGROUND_HELPER_DELAY"); d != "" {
			delay, err := time.ParseDuration(d)
			if err != nil {
				t.Fatalf("CHARLY_CLI_FOREGROUND_HELPER_DELAY: %v", err)
			}
			time.Sleep(delay)
		}
		child := writeShellHelper(t, `read x; echo "got=$x"`)
		reply := runCliSubcommandWithIO(context.Background(), child, spec.CliRequest{Argv: []string{"shell", "web"}}, time.Second, os.Stdout, os.Stderr)
		fmt.Printf("exit=%d error=%q\n", reply.ExitCode, reply.Error)
		return
	}
	if _, err := exec.LookPath("script"); err != nil {
		t.Skipf("script(1) unavailable: %v", err)
	}
	window := helperForegroundWindow(t)
	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()
	got, err := helperForegroundRun(ctx)
	if err != nil || !strings.Contains(got, "got=hello") || !strings.Contains(got, `exit=0 error=""`) {
		t.Fatalf("helper under a terminal within the %s window derived from this host: err=%v (ctx %v)\n%s", window, err, ctx.Err(), got)
	}
}

// The arm: a healthy helper delayed past a deliberately short window is killed by the deadline.
// With the window derived from healthy samples and this arm firing when it is lowered below
// them, a constant that is too short fails in this suite rather than on a loaded runner.
func TestRunCliSubcommandForegroundDeadlineArm(t *testing.T) {
	if _, err := exec.LookPath("script"); err != nil {
		t.Skipf("script(1) unavailable: %v", err)
	}
	const window = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()
	cmd := helperForegroundCommand(ctx)
	cmd.Env = append(cmd.Env, "CHARLY_CLI_FOREGROUND_HELPER_DELAY=3s")
	out, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("a helper delayed past the %s window was not killed by the deadline: err=%v ctx=%v\n%s", window, err, ctx.Err(), out)
	}
}
