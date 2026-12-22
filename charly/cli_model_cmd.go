package main

import (
	"encoding/json"
	"os"
	"sort"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/clireflect"
	"github.com/opencharly/spec/spec"
)

// cli_model_cmd.go implements `charly __cli-model` — the hidden seam that emits charly's
// kong command tree as an spec.CLIModel JSON document on stdout. It is the host half of the
// CLI-reflection contract: a plugin that must mirror the WHOLE charly CLI
// (such as an MCP server) runs this command to learn
// every leaf + its args WITHOUT importing the package-main CLI struct, then drives each
// command by running `charly <path…> <args>`. Reflecting over the CLI is intrinsic to
// the binary, so this stays in core.

// CliModelCmd: `charly __cli-model` (hidden machinery).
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
