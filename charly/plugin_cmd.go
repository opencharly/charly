package main

import (
	"errors"
	"fmt"

	"github.com/opencharly/spec/transport"
)

// PluginInternalCmd is the hidden `__plugin` command group — the plugin
// server/relay plumbing the registry spawns. Users never type it; the normal
// verbs (charly check, charly deploy add, …) drive it invisibly.
type PluginInternalCmd struct {
	Serve PluginServeCmd `cmd:"" help:"serve the in-process providers over go-plugin gRPC (internal)"`
	List  PluginListCmd  `cmd:"" help:"list the registered providers and their capabilities"`
}

// PluginServeCmd serves the host service over go-plugin gRPC (the one Charly service, D-PROTO-1):
// the rows core answers to a plugin. transport.Serve writes the handshake to stdout and blocks
// serving; the host reaps it via client.Kill, and transport.Serve's parent-death watch
// self-terminates this process if the host dies without reaping.
type PluginServeCmd struct{}

func (c *PluginServeCmd) Run() error {
	srv := coreHostServer()
	if srv == nil {
		return errors.New("__plugin serve: the host service is unavailable")
	}
	transport.Serve(srv)
	return nil
}

// PluginListCmd prints the registered providers ("<class>:<word>"), one per line.
type PluginListCmd struct{}

func (c *PluginListCmd) Run() error { //nolint:unparam // Kong Run signature requires the error return
	for _, p := range providerRegistry.allProviders() {
		fmt.Printf("%s:%s\n", p.Class(), p.Reserved())
	}
	return nil
}
