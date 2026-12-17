package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/opencharly/spec/poll"
	"github.com/opencharly/spec/spec"
)

// rebootVenueAndWait reboots a charly-owned guest over the executor and waits for it to
// return, with the user's readiness bounds. Needed by kernel-module candies (e.g.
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
