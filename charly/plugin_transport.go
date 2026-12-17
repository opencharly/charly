package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/opencharly/spec/proc"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/storeroot"
	"github.com/opencharly/spec/transport"
)

// PluginTransport connects to a plugin and returns its self-contained unit (its Providers AND its
// CUE schema, lifted from the Describe row) plus a closer that tears the connection down. The
// loader gates the unit's schema and registers the providers into providerRegistry; the closer is
// held by the registry and run at Close(). The host code above this interface NEVER branches on
// builtin vs external — that is the whole point of the unit (the zero-distinction seam).
type PluginTransport interface {
	Connect(ctx context.Context) (*PluginUnit, io.Closer, error)
}

// InProcTransport is a compiled-in plugin's "Describe channel": no socket, no subprocess.
type InProcTransport struct{ Unit *PluginUnit }

func (t *InProcTransport) Connect(context.Context) (*PluginUnit, io.Closer, error) {
	return t.Unit, io.NopCloser(nil), nil
}

// LocalTransport runs a plugin binary as a same-host subprocess over DESIGN D-PROTO-2's two Unix
// sockets: the plugin serves the Charly service on CHARLY_PLUGIN_SOCKET and reaches core's host
// service on CHARLY_HOST_SOCKET. The child receives an empty environment holding only those two
// variables, no inherited working directory and no terminal.
type LocalTransport struct {
	BinPath string   // the plugin provider binary
	Args    []string // serve args; default ["serve"]
	// ReadyTimeout bounds the describe readiness read. Zero → pluginReadyTimeout.
	ReadyTimeout time.Duration
	// Caller is the identity of the plugin this transport connects (D-PROTO-12).
	Caller string
}

func (t *LocalTransport) readyTimeout() time.Duration {
	if t.ReadyTimeout > 0 {
		return t.ReadyTimeout
	}
	return pluginReadyTimeout
}

// startTimeout bounds the child spawn and socket listen (the start phase) with the resolved
// readiness per_attempt, as the go-plugin spawn leg did.
func (t *LocalTransport) startTimeout() time.Duration {
	if d := loadedReadiness().PerAttempt; d > 0 {
		return d
	}
	return pluginReadyTimeout
}

var pluginSocketSeq atomic.Uint64

func (t *LocalTransport) Connect(ctx context.Context) (*PluginUnit, io.Closer, error) {
	args := t.Args
	if len(args) == 0 {
		args = []string{"serve"}
	}
	sockDir, err := pluginSocketDir()
	if err != nil {
		return nil, nil, fmt.Errorf("plugin socket directory: %w", err)
	}
	pluginSock := filepath.Join(sockDir, fmt.Sprintf("p-%d.sock", pluginSocketSeq.Add(1)))
	hostSock, stopHost, err := startHostSocket(t.Caller)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin host service socket: %w", err)
	}
	cmd := exec.Command(t.BinPath, args...)
	// D-PROTO-2: an empty environment plus only the two Unix socket variables; no inherited
	// working directory or terminal.
	cmd.Env = []string{
		transport.PluginSocketEnv + "=" + pluginSock,
		transport.HostSocketEnv + "=" + hostSock,
	}
	if runtimeRoot, rerr := storeroot.Dir(storeroot.RootRuntime); rerr == nil {
		cmd.Dir = runtimeRoot
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdoutW, stderrW, closeLogs, err := pluginLogPipes()
	if err != nil {
		stopHost()
		return nil, nil, fmt.Errorf("plugin log pipes: %w", err)
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if err := cmd.Start(); err != nil {
		_ = stdoutW.Close()
		_ = stderrW.Close()
		closeLogs()
		stopHost()
		return nil, nil, pluginPhase("start", fmt.Errorf("plugin spawn: %w", err))
	}
	_ = stdoutW.Close()
	_ = stderrW.Close()
	proc := startPluginProc(cmd)
	unit, conn, err := connectAndDescribe(ctx, proc, pluginSock, t.startTimeout(), t.readyTimeout())
	if err != nil {
		proc.terminate(pluginTeardownGrace)
		_ = os.Remove(pluginSock)
		closeLogs()
		stopHost()
		return nil, nil, err
	}
	return unit, &clientCloser{
		conn: conn, proc: proc, stopHost: stopHost, closeLogs: closeLogs, pluginSock: pluginSock,
	}, nil
}

// pluginLogPipes returns pipes whose read ends core forwards to its invocation log (stderr), so
// plugin stdout/stderr are not part of the protocol and the child inherits no terminal handle.
func pluginLogPipes() (stdoutW, stderrW *os.File, closeLogs func(), err error) {
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, nil, nil, err
	}
	go func() { _, _ = io.Copy(os.Stderr, outR); _ = outR.Close() }()
	go func() { _, _ = io.Copy(os.Stderr, errR); _ = errR.Close() }()
	closeLogs = func() {
		_ = outW.Close()
		_ = errW.Close()
		_ = outR.Close()
		_ = errR.Close()
	}
	return outW, errW, closeLogs, nil
}

// pluginProc tracks a started plugin child and its exit.
type pluginProc struct {
	cmd  *exec.Cmd
	done chan struct{}
	mu   sync.Mutex
	err  error
}

func startPluginProc(cmd *exec.Cmd) *pluginProc {
	p := &pluginProc{cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		close(p.done)
	}()
	return p
}

func (p *pluginProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *pluginProc) exitErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *pluginProc) pid() int { return processPid(p.cmd) }

// terminate stops the child and its process group within grace.
func (p *pluginProc) terminate(grace time.Duration) {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	if p.exited() {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-p.done:
		return
	case <-time.After(grace):
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	select {
	case <-p.done:
	case <-time.After(grace):
	}
}

// processPid returns cmd's OS pid once it has been started, or 0 when cmd is nil or not yet
// started. Nil-safe: the idle guard's CPU-progress source is simply absent at 0.
func processPid(cmd *exec.Cmd) int {
	if cmd == nil || cmd.Process == nil {
		return 0
	}
	return cmd.Process.Pid
}

// connectAndDescribe dials the plugin's CHARLY_PLUGIN_SOCKET and reads its capability manifest
// (Describe). On any failure it returns the phase named for the bounded connect error.
func connectAndDescribe(ctx context.Context, proc *pluginProc, pluginSock string, startTimeout, readTimeout time.Duration) (*PluginUnit, *transport.Conn, error) {
	waitCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	exitCtx, cancelExit := context.WithCancel(waitCtx)
	defer cancelExit()
	go func() {
		select {
		case <-proc.done:
			cancelExit()
		case <-exitCtx.Done():
		}
	}()
	conn, err := transport.Connect(exitCtx, pluginSock)
	if err != nil {
		if proc.exited() {
			return nil, nil, pluginPhase("start", fmt.Errorf("plugin process exited before serving: %w", proc.exitErr()))
		}
		return nil, nil, pluginPhase("start", err)
	}
	caps, err := describeBounded(ctx, conn, readTimeout)
	if err != nil {
		_ = conn.Close()
		return nil, nil, pluginPhase("describe", err)
	}
	unit, err := buildUnit(conn, caps, proc.pid())
	if err != nil {
		_ = conn.Close()
		return nil, nil, pluginPhase("protocol-gate", err)
	}
	return unit, conn, nil
}

// clientCloser tears down a connected plugin: the shutdown RPC (D-PROTO-4), the socket
// connection, the bounded process reap and the per-plugin host socket.
type clientCloser struct {
	conn       *transport.Conn
	proc       *pluginProc
	stopHost   func()
	closeLogs  func()
	pluginSock string
}

func (cc *clientCloser) Close() error {
	if cc.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), pluginTeardownGrace)
		_, _ = cc.conn.Charly.Shutdown(ctx, &pb.Empty{})
		cancel()
		_ = cc.conn.Close()
	}
	if cc.proc != nil {
		cc.proc.terminate(pluginTeardownGrace)
	}
	if cc.pluginSock != "" {
		_ = os.Remove(cc.pluginSock)
	}
	if cc.closeLogs != nil {
		cc.closeLogs()
	}
	if cc.stopHost != nil {
		cc.stopHost()
	}
	return nil
}

// pluginSockets is the ONE directory every out-of-process plugin this charly spawns creates its
// unix sockets in. Inside this directory those sockets go when reapPlugins removes it, on every
// exit path including a catchable signal (it is a shutdown hook); after a SIGKILL of charly the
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
	runtimeRoot, err := storeroot.Dir(storeroot.RootRuntime)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(runtimeRoot, 0o700); err != nil {
		return "", fmt.Errorf("runtime root %s: %w", runtimeRoot, err)
	}
	dir, release, err := proc.MkdirTempHeld(runtimeRoot, "charly-plugin-sock-")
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
	if pluginSockets.release != nil {
		pluginSockets.release()
	}
	pluginSockets.dir, pluginSockets.release = "", nil
}
