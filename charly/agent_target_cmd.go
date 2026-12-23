package main

// AgentTargetInternalCmd is the fixed remote endpoint used by transport: it serves the one Charly
// service (the host rows and the relay to other keys' owners) over stdio.
type AgentTargetInternalCmd struct {
	Serve AgentTargetServeCmd `cmd:"" help:"serve provider gRPC on stdin/stdout"`
}

type AgentTargetServeCmd struct {
	Stdio bool `name:"stdio" help:"serve one gRPC connection on stdin/stdout" required:""`
}
