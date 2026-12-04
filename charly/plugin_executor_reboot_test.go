package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opencharly/spec/poll"
	"github.com/opencharly/spec/spec"
)

// rebootFakeExec answers boot_id reads from a script: each entry is one answer, an empty
// string is "the guest does not answer"; the last entry repeats once the script runs out.
type rebootFakeExec struct {
	spec.DeployExecutor
	mu        sync.Mutex
	answers   []string
	reads     int
	scheduled []string
	schedErr  error
}

func (f *rebootFakeExec) Venue() string { return "ssh://fake-guest" }

func (f *rebootFakeExec) RunSystem(_ context.Context, script string, _ spec.EmitOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scheduled = append(f.scheduled, script)
	return f.schedErr
}

func (f *rebootFakeExec) RunCapture(_ context.Context, _ string) (string, string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(f.reads, len(f.answers)-1)
	f.reads++
	if f.answers[i] == "" {
		return "", "", 255, errors.New("ssh: connect to host fake-guest port 22: Connection refused")
	}
	return f.answers[i] + "\n", "", 0, nil
}

// fastReadiness bounds both reboot phases in milliseconds, so a wait that cannot finish
// fails the test quickly instead of hanging it.
func fastReadiness() poll.ResolvedReadiness {
	return poll.ResolvedReadiness{
		IntervalLocal: time.Millisecond, IntervalRemote: time.Millisecond, IntervalHeavy: time.Millisecond,
		PerAttempt: time.Second, PerAttemptHeavy: time.Second,
		StopGrace: 50 * time.Millisecond, AbsoluteCap: 50 * time.Millisecond,
	}
}

func TestRebootAndWait_ReturnsOnANewBootID(t *testing.T) {
	f := &rebootFakeExec{answers: []string{"old", "old", "", "", "new"}}
	if err := rebootAndWait(context.Background(), f, "k3s-kernel", spec.EmitOpts{}, fastReadiness()); err != nil {
		t.Fatalf("a guest that went down and came back on a new boot_id failed the wait: %v", err)
	}
	if len(f.scheduled) != 1 || f.scheduled[0] != rebootScheduleScript {
		t.Fatalf("scheduled %q, want exactly the PID1-owned schedule %q", f.scheduled, rebootScheduleScript)
	}
}

func TestRebootAndWait_ASchedulingFailureIsTheError(t *testing.T) {
	f := &rebootFakeExec{answers: []string{"old"}, schedErr: errors.New("exit status 1")}
	err := rebootAndWait(context.Background(), f, "k3s-kernel", spec.EmitOpts{}, fastReadiness())
	if err == nil || !strings.Contains(err.Error(), "reboot did not start") || !strings.Contains(err.Error(), "scheduling the reboot failed") {
		t.Fatalf("a refused reboot request returned %v, want it named as the reason the reboot did not start", err)
	}
	if f.reads != 1 {
		t.Fatalf("the wait polled %d times after a refused request, want only the boot_id read before it", f.reads)
	}
}

func TestRebootAndWait_AGuestThatNeverGoesDownFailsFast(t *testing.T) {
	f := &rebootFakeExec{answers: []string{"old"}}
	start := time.Now()
	err := rebootAndWait(context.Background(), f, "k3s-kernel", spec.EmitOpts{}, fastReadiness())
	if err == nil || !strings.Contains(err.Error(), "reboot did not start") || !strings.Contains(err.Error(), "old boot_id old") {
		t.Fatalf("a guest that kept its boot_id returned %v, want \"reboot did not start\" naming the old boot_id", err)
	}
	if !errors.Is(err, poll.ErrPollCapExceeded) {
		t.Fatalf("want the stop-grace cap in the chain, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the went-down phase took %s, want it bounded by the stop grace", elapsed)
	}
}

func TestRebootAndWait_AGuestThatDoesNotReturnNamesTheLastAnswer(t *testing.T) {
	f := &rebootFakeExec{answers: []string{"old", ""}}
	err := rebootAndWait(context.Background(), f, "k3s-kernel", spec.EmitOpts{}, fastReadiness())
	if err == nil || !strings.Contains(err.Error(), "did not return after reboot") || !strings.Contains(err.Error(), "no answer: ssh: connect to host fake-guest port 22: Connection refused") {
		t.Fatalf("a guest that never came back returned %v, want the last answer (the executor's error) in it", err)
	}
}

func TestRebootAndWait_AnUnreadableBootIDIsAnError(t *testing.T) {
	f := &rebootFakeExec{answers: []string{""}}
	err := rebootAndWait(context.Background(), f, "k3s-kernel", spec.EmitOpts{}, fastReadiness())
	if err == nil || !strings.Contains(err.Error(), "reading the boot_id before the reboot") {
		t.Fatalf("an unreadable boot_id returned %v, want an error before any reboot is requested", err)
	}
	if len(f.scheduled) != 0 {
		t.Fatalf("a reboot was requested without a boot_id to compare against: %q", f.scheduled)
	}
}

// TestRebootAndWait_TheOldBootIDIsNotBack: a guest that drops one probe and then answers on its
// old boot_id has not rebooted, so the wait does not accept it as back.
func TestRebootAndWait_TheOldBootIDIsNotBack(t *testing.T) {
	f := &rebootFakeExec{answers: []string{"old", "", "old"}}
	err := rebootAndWait(context.Background(), f, "k3s-kernel", spec.EmitOpts{}, fastReadiness())
	if err == nil || !strings.Contains(err.Error(), "last answer: boot_id old") {
		t.Fatalf("a guest answering its old boot_id after a dropped probe returned %v, want \"did not return\" naming boot_id old", err)
	}
}
