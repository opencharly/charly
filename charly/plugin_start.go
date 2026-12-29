package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// pluginReadyTimeout bounds the wait for a started plugin to describe itself. A healthy one takes
// milliseconds; building it comes first and is outside the bound.
const pluginReadyTimeout = 2 * time.Minute

// pluginInstance is a running plugin: the client of its service, and the methods of each key it serves.
type pluginInstance struct {
	client  pb.CharlyClient
	methods map[spec.Key][]spec.Word
	stop    func()          // of a process
	host    pb.CharlyClient // of a built-in one
	// api is what its apis take and answer in a project.
	api func(*callProject) *apiMessages
}

// callContext is what a call of this plugin runs in. A built-in plugin finds its host service there, the one
// a process reaches on the socket it inherits (D-PROTO-3).
func (p *pluginInstance) callContext(ctx context.Context, identity spec.Ref) context.Context {
	if p.host == nil {
		return ctx
	}
	return sdk.ContextWithExecutor(ctx, sdk.NewInProcExecutor(p.host, string(identity)))
}

// startBuiltin is the copy of the plugin p the binary carries, which runs in this process (D-CORE-4).
func startBuiltin(ctx context.Context, p servingPlugin, server pb.CharlyServer) (*pluginInstance, error) {
	client := hostsvc.NewInProcClient(server)
	ctx, cancel := context.WithTimeout(ctx, pluginReadyTimeout)
	defer cancel()
	methods, err := pluginMethods(ctx, p, client)
	if err != nil {
		return nil, err
	}
	return &pluginInstance{client: client, methods: methods, host: hostsvc.NewInProcClient(coreHostServerFor(p.Key))}, nil
}

// pluginMethods asks the plugin p what it serves, and refuses what its candy does not state.
func pluginMethods(ctx context.Context, p servingPlugin, client pb.CharlyClient) (map[spec.Key][]spec.Word, error) {
	desc, err := readPluginDescription(ctx, func(ctx context.Context, in *pb.Empty) (*pb.DescribeOutput, error) {
		return client.Describe(ctx, in)
	}, p.Module, p.Provide)
	if err != nil {
		return nil, err
	}
	return describedMethods(desc), nil
}

// startProcess starts `<binary> serve` for the plugin p and waits, up to ready, until it has described itself.
// The process gets two sockets and the variables that number them, and nothing else of this process: no
// environment, no working directory, no terminal (D-PROTO-2). It ends when core closes its end of the first.
func startProcess(ctx context.Context, p servingPlugin, command []string, ready time.Duration) (*pluginInstance, error) {
	serve, serveEnd, err := socketPair()
	if err != nil {
		return nil, err
	}
	host, hostEnd, err := socketPair()
	if err != nil {
		return nil, errors.Join(err, serve.Close(), serveEnd.Close())
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env = []string{transport.PluginSocketEnv + "=3", transport.HostSocketEnv + "=4"}
	cmd.ExtraFiles = []*os.File{serveEnd, hostEnd}
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = invocationLog{}, invocationLog{}
	cmd.WaitDelay = callGrace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	err = errors.Join(err, serveEnd.Close(), hostEnd.Close())
	if err != nil && cmd.Process == nil {
		return nil, errors.Join(err, serve.Close(), host.Close())
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	go func() {
		_ = transport.ServeConn(host, func(s *grpc.Server) { pb.RegisterCharlyServer(s, coreHostServerFor(p.Key)) })
	}()
	var conn *transport.Conn
	end := func() {
		if conn != nil {
			_ = conn.Close()
		}
		_ = serve.Close()
		select {
		case <-exited:
		case <-time.After(callGrace):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-exited
		}
		_ = host.Close()
	}
	if err != nil {
		end()
		return nil, err
	}
	if conn, err = transport.Connect(serve); err != nil {
		end()
		return nil, err
	}
	bounded, cancel := context.WithTimeout(ctx, ready)
	defer cancel()
	methods, err := pluginMethods(bounded, p, conn.Charly)
	if err != nil {
		// The plugin is told the same deadline, and may say that it passed before core's own timer does.
		late := ctx.Err() == nil && (bounded.Err() != nil || status.Code(err) == codes.DeadlineExceeded)
		end()
		if late {
			return nil, fmt.Errorf("it did not become ready within %s: %w", ready, err)
		}
		return nil, fmt.Errorf("%w (its process: %s)", err, cmd.ProcessState)
	}
	return &pluginInstance{client: conn.Charly, methods: methods, stop: func() {
		grace, cancel := context.WithTimeout(context.Background(), callGrace)
		defer cancel()
		_, _ = conn.Charly.Shutdown(grace, &pb.Empty{})
		end()
	}}, nil
}

// socketPair is one connected pair of sockets: the end core keeps, and the one a plugin inherits.
func socketPair() (net.Conn, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("socket pair: %w", err)
	}
	ours, theirs := os.NewFile(uintptr(fds[0]), "core"), os.NewFile(uintptr(fds[1]), "plugin")
	conn, err := net.FileConn(ours)
	if err := errors.Join(err, ours.Close()); err != nil {
		return nil, nil, errors.Join(err, theirs.Close())
	}
	return conn, theirs, nil
}

// invocationLog takes what plugins print, which is no part of the protocol (D-PROTO-10). It is no file, so a
// plugin gets a pipe and never the terminal. What core says during a call goes there too.
type invocationLog struct{}

func (invocationLog) Write(b []byte) (int, error) {
	if _, err := os.Stderr.Write(typedKeys.logLine(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}
