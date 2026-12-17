package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/hashicorp/go-hclog"
	plugin "github.com/hashicorp/go-plugin"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/transport"
)

// PluginTransport connects to a plugin and returns its self-contained unit (its
// Providers AND its CUE schema, lifted from the Describe channel) plus a closer
// that tears the connection down. The loader gates the unit's schema and registers
// the providers into providerRegistry; the closer is held by the registry and run
// at Close(). The host code above this interface NEVER branches on builtin vs
// external — that is the whole point of the unit (the zero-distinction seam).
//
// C0 ships LocalTransport (same-host subprocess) + InProcTransport (the builtin's
// in-proc Describe channel). ExecutorTransport (deliver charly into a venue →
// __plugin serve → ssh-`L` forward → reattach) and BridgeTransport (pod↔pod TCP +
// manual mTLS) land in the out-of-proc-on-a-bed follow-up cutover, where they are
// proven end-to-end on a disposable bed (the RDD spikes already proved the
// mechanism).
type PluginTransport interface {
	Connect(ctx context.Context) (*PluginUnit, io.Closer, error)
}

// InProcTransport is a built-in plugin's "Describe channel": no socket, no
// subprocess — the in-tree unit (its providers + its embedded schema) is handed
// straight back. It exists so the host's load/gate/validate path is byte-identical
// for an in-proc builtin and an out-of-proc external (directive: the host must not
// special-case builtin vs external).
type InProcTransport struct{ Unit *PluginUnit }

func (t *InProcTransport) Connect(context.Context) (*PluginUnit, io.Closer, error) {
	return t.Unit, io.NopCloser(nil), nil
}

// LocalTransport runs a plugin provider binary as a same-host subprocess — the
// standard go-plugin exec model, the one path where AutoMTLS applies (charly
// execs the child, so the mutual cert exchange happens).
type LocalTransport struct {
	BinPath string   // the plugin provider binary
	Args    []string // serve args; default ["__plugin","serve"]
	// ReadyTimeout bounds the readiness READ this transport performs after the go-plugin
	// handshake (describe). Zero → pluginReadyTimeout. A field rather than a bare constant
	// reference so the charly#588 regression tests can drive the REAL connect path with a short
	// bound instead of waiting out the production one (plugin_connect_deadline_test.go).
	ReadyTimeout time.Duration
	// Caller is the identity of the plugin this transport connects (D-PROTO-12): the plugin's
	// host service attributes its requests to it.
	Caller string
}

// readyTimeout is the effective readiness-READ bound: the transport's own, else pluginReadyTimeout.
func (t *LocalTransport) readyTimeout() time.Duration {
	if t.ReadyTimeout > 0 {
		return t.ReadyTimeout
	}
	return pluginReadyTimeout
}

func (t *LocalTransport) Connect(ctx context.Context) (*PluginUnit, io.Closer, error) {
	args := t.Args
	if len(args) == 0 {
		args = []string{"__plugin", "serve"}
	}
	cmd := exec.Command(t.BinPath, args...)
	// Thread the host's RESOLVED readiness into the plugin via CHARLY_READINESS_* env, so its
	// poll.ResolveReadiness reads the same bounds the host resolved. Other plugins
	// ignore the unknown env; the vm plugin's poll-gates honor it.
	cmd.Env = append(os.Environ(), readinessPluginEnv()...)
	// Thread the host's own executable path so a command plugin that must shell BACK to
	// charly (the MCP bridge fork/execs `charly __cli-model` + `charly <cmd>`) calls the
	// SAME binary that spawned it, not whatever `charly` happens to be on PATH.
	if exe, err := os.Executable(); err == nil {
		cmd.Env = append(cmd.Env, "CHARLY_BIN="+exe)
	}
	sockDir, err := pluginSocketDir()
	if err != nil {
		return nil, nil, fmt.Errorf("plugin socket directory: %w", err)
	}
	cmd.Env = append(cmd.Env, plugin.EnvUnixSocketDir+"="+sockDir)
	// D-PROTO-2: core serves the host service for this plugin on its own socket; the plugin dials
	// it with transport.HostClient.
	hostSock, stopHost, err := startHostSocket(t.Caller)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin host service socket: %w", err)
	}
	cmd.Env = append(cmd.Env, "CHARLY_HOST_SOCKET="+hostSock)
	client := plugin.NewClient(localPluginClientConfig(cmd))
	unit, err := connectAndDescribe(ctx, client, t.readyTimeout(), func() { killPluginClient(client, cmd) }, cmd)
	if err != nil {
		stopHost()
		return nil, nil, err
	}
	return unit, &clientCloser{c: client, cmd: cmd, stopHost: stopHost}, nil
}

// localPluginClientConfig builds the go-plugin client config for an out-of-process provider spawn.
// Split out of Connect so the StartTimeout bound below is directly assertable without spawning a
// real child.
func localPluginClientConfig(cmd *exec.Cmd) *plugin.ClientConfig {
	return &plugin.ClientConfig{
		HandshakeConfig:  transport.Handshake,
		Plugins:          transport.PluginMap(nil),
		Cmd:              cmd,
		AllowedProtocols: []plugin.Protocol{plugin.ProtocolGRPC},
		AutoMTLS:         true,
		Logger:           pluginClientLogger(os.Stderr),
		// A plugin's own stdout/stderr go to charly's, i.e. to the user's terminal.
		//
		// go-plugin defaults BOTH to io.Discard (client.go NewClient), so every line a plugin
		// printed in serve mode vanished. That was survivable while a COMMAND always became the
		// process (its own stdout WAS the terminal), but not now that a non-interactive command
		// dispatches over the broker-backed Invoke(OpRun) lane (dispatchCommand): the front-end
		// prints its run report there and has no other channel, so discarding it would make the
		// new lane a SILENT substitute for the exec lane — `charly pipeline run --dry-run` went
		// from printing its dry-run line to printing nothing (opencharly/charly#1006). Forwarding
		// restores the observability the exec lane had, for a command and for a plugin's own
		// diagnostics alike. The child's os.Std{out,err} are REDIRECTED into these writers, so no
		// plugin stdout bytes are lost to the go-plugin handshake.
		SyncStdout: os.Stdout,
		SyncStderr: os.Stderr,
		// Bound the exec→handshake window with the RESOLVED readiness per-attempt
		// bound instead of go-plugin's unconfigurable 60s default (client.go:398). The window
		// covers only spawning the already-built binary and completing its handshake — the build
		// runs before Connect — but under heavy parallel load that is exactly where a healthy
		// child starves: on the 32-bed roster the host went into an OOM storm and children were
		// SIGKILLed mid-handshake, surfacing as "plugin did not connect" on beds whose plugins
		// were themselves fine.
		//
		// per_attempt is the readiness field whose documented meaning is "how long may ONE
		// attempt at an operation take" (per_attempt_heavy is for a whole multi-probe pass, not a
		// single spawn), so this reuses the one configured answer rather than adding a second
		// source of truth: a user running a heavier roster raises
		// CHARLY_READINESS_PER_ATTEMPT and every wait in the system, this one included, moves
		// together.
		StartTimeout: loadedReadiness().PerAttempt,
	}
}

// handshakeHonoringCaller runs go-plugin's spawn and handshake so that the caller's context ends the
// wait. client.Client takes no context: it waits for the child's handshake line under StartTimeout
// alone, so a caller that cancels while a slow child is still starting (a large binary under load,
// or under the race detector, takes seconds to exec) would otherwise wait the whole spawn out
// before the cancellation is noticed at the describe leg.
//
// On cancellation it returns the caller's error at once and reports reaping=true: the child is
// torn down by a goroutine that first waits for client.Client to return, because go-plugin's Start
// writes the command's process while it starts, and a teardown that read it concurrently would race
// it. The caller must not run its own teardown when reaping is true; the child lives at most until
// its start completes or StartTimeout ends it.
func handshakeHonoringCaller(ctx context.Context, client *plugin.Client, teardown func()) (rpc plugin.ClientProtocol, reaping bool, err error) {
	type result struct {
		rpc plugin.ClientProtocol
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, e := client.Client()
		done <- result{r, e}
	}()
	select {
	case r := <-done:
		return r.rpc, false, r.err
	case <-ctx.Done():
		go func() {
			<-done
			teardown()
		}()
		return nil, true, ctx.Err()
	}
}

// processPid returns cmd's OS pid once it has been started, or 0 when cmd is nil or not
// yet started. Nil-safe: the idle guard's CPU-progress source is simply absent at 0.
func processPid(cmd *exec.Cmd) int {
	if cmd == nil || cmd.Process == nil {
		return 0
	}
	return cmd.Process.Pid
}

func pluginClientLogger(output io.Writer) hclog.Logger {
	return hclog.New(&hclog.LoggerOptions{
		Name:   "charly.plugin",
		Level:  hclog.Warn,
		Output: output,
	})
}

// connectAndDescribe dispenses the uniform plugin, reads its capability manifest
// (providers + schema, both over the Describe channel), and builds the unit.
//
// On any failure it runs teardown — the caller's bounded killPluginClient, NOT a bare
// client.Kill() (whose graceful Shutdown RPC carries no deadline and can therefore park forever,
// swallowing the very error it is cleaning up after: charly#588) — and wraps the failure with the
// PHASE it came from, so a bounded connect can name the wait that never finished.
//
// readTimeout bounds ONLY the readiness read (the describe leg), started after the handshake — see
// pluginReadyTimeout for why the bound belongs to that leg and not to the whole connect.
func connectAndDescribe(ctx context.Context, client *plugin.Client, readTimeout time.Duration, teardown func(), cmd *exec.Cmd) (*PluginUnit, error) {
	rpc, reaping, err := handshakeHonoringCaller(ctx, client, teardown)
	if err != nil {
		if !reaping {
			teardown()
		}
		return nil, pluginPhase("start/handshake", fmt.Errorf("plugin client: %w", err))
	}
	// The plugin process is STARTED only now (client.Client spawns it), so its pid is
	// available only here — capture it for the idle guard's CPU-progress poll.
	pid := processPid(cmd)
	raw, err := rpc.Dispense(transport.DispenseKey)
	if err != nil {
		teardown()
		return nil, pluginPhase("dispense", fmt.Errorf("plugin dispense: %w", err))
	}
	conn, ok := raw.(*transport.Conn)
	if !ok {
		teardown()
		return nil, fmt.Errorf("plugin: unexpected dispensed type %T", raw)
	}
	caps, err := describeBounded(ctx, conn, readTimeout)
	if err != nil {
		teardown()
		return nil, pluginPhase("describe", fmt.Errorf("plugin describe: %w", err))
	}
	// buildUnit applies the protocol-version gate (a readable refusal, not a later
	// wire panic) before lifting caps → unit.
	unit, err := buildUnit(conn, caps, pid)
	if err != nil {
		teardown()
		return nil, pluginPhase("protocol-gate", err)
	}
	return unit, nil
}

// clientCloser adapts a go-plugin client to io.Closer. Close() runs the BOUNDED teardown: it sends
// the gRPC Shutdown control RPC that stops the plugin's server and then terminates the child
// process — the authoritative reaper (go-plugin's server does NOT self-exit merely because a
// connection dropped; it must be told to stop). The host runs every closer via
// providerRegistry.Close on exit / on a shutdown signal; the plugin SDK's parent-death watch is the
// backstop for the paths where that never runs (crash / SIGKILL / os.Exit).
//
// The teardown is bounded (killPluginClient) rather than a bare client.Kill() so a plugin that
// never answers the Shutdown RPC cannot make charly hang at EXIT — the same unbounded-RPC character
// charly#588 fixed on the connect path, on the one teardown path every connected plugin goes
// through. cmd is the spawned child, the handle the force-reap needs.
type clientCloser struct {
	c        *plugin.Client
	cmd      *exec.Cmd
	stopHost func()
}

func (cc *clientCloser) Close() error {
	killPluginClient(cc.c, cc.cmd)
	if cc.stopHost != nil {
		cc.stopHost()
	}
	return nil
}

// pluginSockets is the ONE directory every out-of-process plugin this charly spawns creates its
// unix sockets in (go-plugin's PLUGIN_UNIX_SOCKET_DIR). Without it each plugin server creates
// `$TMPDIR/plugin<N>`, and a plugin that is killed, or exits through the SDK's parent-death
// watch, never closes its listener, so its socket stays in `$TMPDIR` for good. Inside this
// directory those sockets go when reapPlugins removes it, on every exit path including a
// catchable signal (it is a shutdown hook); after a SIGKILL of charly the
// directory is no longer held, so the next charly's stale-temp sweep reaps it.
var pluginSockets struct {
	mu      sync.Mutex
	dir     string
	release func()
}

// pluginSocketDir returns the process's plugin socket directory, creating it (held) on first use.
func pluginSocketDir() (string, error) {
	pluginSockets.mu.Lock()
	defer pluginSockets.mu.Unlock()
	if pluginSockets.dir != "" {
		return pluginSockets.dir, nil
	}
	dir, release, err := proc.MkdirTempHeld("", "charly-plugin-sock-")
	if err != nil {
		return "", err
	}
	pluginSockets.dir, pluginSockets.release = dir, release
	return dir, nil
}

// removePluginSocketDir removes the socket directory once every plugin is reaped. Idempotent; a
// later spawn creates a fresh directory.
func removePluginSocketDir() {
	pluginSockets.mu.Lock()
	defer pluginSockets.mu.Unlock()
	if pluginSockets.dir == "" {
		return
	}
	_ = os.RemoveAll(pluginSockets.dir)
	pluginSockets.release()
	pluginSockets.dir, pluginSockets.release = "", nil
}
