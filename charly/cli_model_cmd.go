package main

import (
	"encoding/json"
	"os"
	"sort"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/clireflect"
	"github.com/opencharly/spec/spec"
)

// CliModelCmd is `charly __cli-model`, which no help lists. It prints charly's command tree as a spec.CLIModel in
// JSON. A plugin that offers every command, such as an MCP server, reads it, and then runs `charly <path…> <args>`.
type CliModelCmd struct{}

func (CliModelCmd) Run() error {
	project, err := thisProject()
	if err != nil {
		return err
	}
	model, err := buildCLIModel(project)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(model)
}

// buildCLIModel is the model of the whole command line: core's own commands, and those of the plugins of
// project, each a leaf that takes its arguments as they are typed.
func buildCLIModel(project *projectRegistry) (*spec.CLIModel, error) {
	var cli CLI
	cli.Plugins, _ = pluginCommands(project)
	model, err := clireflect.BuildCLIModel(&cli, "charly", CharlyVersion(), "")
	if err != nil {
		return nil, err
	}
	sort.Slice(model.Leaves, func(i, j int) bool { return model.Leaves[i].Path < model.Leaves[j].Path })
	return model, climodel.ValidateGenerated("#CLIModel", model)
}
