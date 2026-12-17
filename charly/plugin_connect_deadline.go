// plugin_connect_deadline.go — THE bound on the plugin readiness READ, plus the bounded teardown
// that lets a failed connect actually report.
//
// charly#588 (RCA): `charly box build` (image-build step) and `charly check live` (plugin
// resolution) were each observed to block INDEFINITELY — the process parked (state S / futex_wait),
// its `__plugin serve` children alive and idle at 0.0% CPU, no step output, no error, and no
// summary.yml for 25+ minutes. The unbounded wait is the readiness READ that follows the handshake:
// describe() → conn.Meta.Describe(ctx, …) (plugin_grpc.go), a plain gRPC unary call issued on the
// loader's context, which is context.Background() at every call site — so a plugin child that
// binds its CHARLY_PLUGIN_SOCKET and then never answers leaves that call parked FOREVER.
//
// The build BEFORE the connect is legitimately slow (a cold `go build` of a candy plus its module
// graph takes minutes), so it must not be bounded by a readiness deadline at all. The bound here
// covers the socket connect and Describe read; a stuck child still returns in ~the bound with
// "readiness read timed out after ...: code = DeadlineExceeded" (plugin_connect_deadline_test.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// pluginReadyTimeout bounds the readiness READ a connect performs (describe → the plugin's
	// capability manifest + CUE schema). Two minutes is ~three orders of magnitude above the
	// healthy cost, so it only ever fires on a plugin that is genuinely not answering.
	pluginReadyTimeout = 2 * time.Minute

	// pluginTeardownGrace bounds EACH half of a teardown: the shutdown RPC / SIGTERM wait and
	// the forced SIGKILL reap.
	pluginTeardownGrace = 5 * time.Second
)

// pluginConnectPhaseError records WHICH phase of a connect a failure came from, so a bounded
// connect can name the wait that never finished (charly#588 ask #2: identify the culprit from the
// log alone). The phases are the legs of connectAndDescribe: "start" (spawn and socket
// connect), "describe" (the readiness READ this file bounds), and "protocol-gate" (the unit
// gate).
type pluginConnectPhaseError struct {
	phase string
	err   error
}

func (e *pluginConnectPhaseError) Error() string { return e.err.Error() }

func (e *pluginConnectPhaseError) Unwrap() error { return e.err }

// pluginPhase wraps err with the connect phase it came from (nil-safe, so a call site can wrap
// without a guard).
func pluginPhase(phase string, err error) error {
	if err == nil {
		return nil
	}
	return &pluginConnectPhaseError{phase: phase, err: err}
}

// pluginConnectPhase reports the phase a failed connect reached, defaulting to "connect" for an
// error that carries no phase marker.
func pluginConnectPhase(err error) string {
	var pe *pluginConnectPhaseError
	if errors.As(err, &pe) {
		return pe.phase
	}
	return "connect"
}

// connectPluginReady is THE plugin-connect entry point for the loader: it runs ONE transport
// connect and returns a NAMED error instead of an anonymous one — the plugin, its source, the phase
// that failed and the readiness bound that expired (charly#588 ask #2, so the next occurrence is
// diagnosable from the log alone). The bound itself lives in the transport (LocalTransport's
// readyTimeout → pluginReadyTimeout), so it covers the readiness read without capping the build
// that precedes it — this seam supplies the IDENTITY, the transport supplies the BOUND.
//
// The context here is deliberately context.Background(): the deadline is the transport's, applied
// to the readiness read itself (describeBounded) rather than to the whole connect, so a slow spawn
// and a slow host build keep their own bounds. This is the ONE place a connect may run on a
// deadline-carrying transport built by the loader.
func connectPluginReady(t PluginTransport, name, source string) (*PluginUnit, io.Closer, error) {
	unit, closer, err := t.Connect(context.Background())
	if err == nil {
		return unit, closer, nil
	}
	if closer != nil {
		_ = closer.Close() // defensive: a failing Connect returns no closer, but a leaked one is a child the host can never reap
	}
	return nil, nil, pluginConnectError(t, name, source, err)
}

// pluginConnectBound reports the readiness bound that governs this transport — its own when it
// carries one (LocalTransport.readyTimeout), else the package default. The error names the bound
// that ACTUALLY applied, so an overridden transport (the regression tests, or a future caller with
// a tighter bound) is reported truthfully instead of being described with the default.
func pluginConnectBound(t PluginTransport, phase string) time.Duration {
	if phase == "start" {
		if b, ok := t.(interface{ startTimeout() time.Duration }); ok {
			return b.startTimeout()
		}
	}
	if b, ok := t.(interface{ readyTimeout() time.Duration }); ok {
		return b.readyTimeout()
	}
	return pluginReadyTimeout
}

// pluginConnectError renders the diagnosable form of a failed plugin connect. A deadline error
// names the bound that expired; every other failure names the same identities without claiming a
// bound it did not hit.
func pluginConnectError(t PluginTransport, name, source string, err error) error {
	phase := pluginConnectPhase(err)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("plugin %s did not become ready within %s (%s phase, source %s): %w",
			name, pluginConnectBound(t, phase), phase, source, err)
	}
	return fmt.Errorf("plugin %s (%s phase, source %s): %w", name, phase, source, err)
}

// boundedTeardown runs kill and returns as soon as it completes; if it is still running after
// grace it runs force (the unconditional reap) and then waits one more grace. It never blocks
// longer than two graces, so a teardown can no longer be the reason a bounded operation still
// hangs. A nil kill is a no-op; a nil force means "wait out the second grace, then return anyway".
func boundedTeardown(kill, force func(), grace time.Duration) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if kill != nil {
			kill()
		}
	}()
	select {
	case <-done:
		return
	case <-time.After(grace):
	}
	if force != nil {
		force()
	}
	select {
	case <-done:
	case <-time.After(grace):
	}
}
