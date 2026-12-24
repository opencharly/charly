package main

import (
	"encoding/json"
	"os"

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
// It holds no command of a plugin, because a `.providers` file says nothing about the arguments of one.
func buildCLIModel() (*spec.CLIModel, error) {
	model, err := clireflect.BuildCLIModel(&CLI{}, "charly", CharlyVersion(), "")
	if err != nil {
		return nil, err
	}
	if err := climodel.ValidateGenerated("#CLIModel", model); err != nil {
		return nil, err
	}
	return model, nil
}
