package main

import (
	"github.com/alecthomas/kong"
)

// CommandProvider is a registered provider that serves a command. This binary has none. KongCommand returns a
// pointer to a struct whose fields enter the model of the command line (cli_model_cmd.go).
type CommandProvider interface {
	Provider
	KongCommand() any
}

// collectCommandPlugins returns the grammar of every CommandProvider, in the order of the registry's keys. The
// model of the command line (cli_model_cmd.go) asks for it.
func collectCommandPlugins() kong.Plugins {
	var plugins kong.Plugins
	for _, p := range providerRegistry.allProviders() {
		if cp, ok := p.(CommandProvider); ok {
			plugins = append(plugins, cp.KongCommand())
		}
	}
	return plugins
}
