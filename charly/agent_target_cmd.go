package main

import (
	"fmt"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

// AgentTargetInternalCmd is the fixed remote endpoint used by transport: it serves the one Charly
// service (the host rows and the relay to other keys' owners) over stdio.
type AgentTargetInternalCmd struct {
	Serve AgentTargetServeCmd `cmd:"" help:"serve provider gRPC on stdin/stdout"`
}

type AgentTargetServeCmd struct {
	Stdio bool `name:"stdio" help:"serve one gRPC connection on stdin/stdout" required:""`
}

func (c *AgentTargetServeCmd) Run() error {
	if !c.Stdio {
		return fmt.Errorf("__agent-target serve: --stdio is required")
	}
	in, out := transport.StdioFiles()
	return transport.ServeStdio(in, out, func(server *grpc.Server) {
		pb.RegisterCharlyServer(server, coreHostServer())
	}, grpc.MaxRecvMsgSize(maxReverseChannelMsgBytes), grpc.MaxSendMsgSize(maxReverseChannelMsgBytes))
}
