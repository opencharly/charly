package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/clireflect"
	"github.com/opencharly/spec/spec"
)

// cli_model_cmd.go implements `charly __cli-model`, which writes the commands of the CLI struct with their
// arguments as JSON (spec.CLIModel), so a program can read them without this package.

// CliModelCmd: `charly __cli-model` (hidden machinery).
type CliModelCmd struct{}

func (CliModelCmd) Run() error {
	model, err := buildCLIModel()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(model)
}

// buildCLIModel returns the model of the command line, which clireflect.BuildCLIModel reads from the CLI struct.
// In this binary that is all of it: no command of a plugin is in the model. A command from a plugin directory
// says nothing about its arguments, and no registered provider serves a command. The code below adds the
// commands of registered providers, when there are any.
func buildCLIModel() (*spec.CLIModel, error) {
	var modelCLI CLI
	modelCLI.Plugins = collectCommandPlugins()
	_, extCmdTable := collectExternalCommandPlugins()
	declaringTop := declaringCommandHolders(extCmdTable)
	modelCLI.Plugins = append(modelCLI.Plugins, declaringTop...)
	model, err := clireflect.BuildCLIModel(&modelCLI, "charly", CharlyVersion(), "")
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(model.Leaves))
	for _, leaf := range model.Leaves {
		seen[leaf.Path] = true
	}
	for _, provider := range providerRegistry.allProviders() {
		if provider.Class() != ClassCommand {
			continue
		}
		carrier, ok := provider.(interface{ CommandModel() *spec.CLIModel })
		if !ok || carrier.CommandModel() == nil {
			continue
		}
		for _, leaf := range carrier.CommandModel().Leaves {
			if seen[leaf.Path] {
				return nil, fmt.Errorf("duplicate reflected command leaf %q", leaf.Path)
			}
			seen[leaf.Path] = true
			model.Leaves = append(model.Leaves, leaf)
		}
	}
	sort.Slice(model.Leaves, func(i, j int) bool { return model.Leaves[i].Path < model.Leaves[j].Path })
	if err := climodel.ValidateGenerated("#CLIModel", model); err != nil {
		return nil, err
	}
	return model, nil
}

// declaringCommandHolders returns the holders of the commands in table that declare subcommands. No command of
// this binary does.
func declaringCommandHolders(table map[string]externalCommandDispatch) kong.Plugins {
	var top kong.Plugins
	for _, d := range table {
		if len(d.subcommands) == 0 {
			continue
		}
		top = append(top, d.holder)
	}
	return top
}
