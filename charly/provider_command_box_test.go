package main

import (
	"testing"

	"github.com/alecthomas/kong"
)

// TestCoreGrammarHoldsNoBoxWord proves core's own grammar carries no `box` command: the word
// belongs to the plugin that serves `subcommand:box` (DESIGN D-PLUG-1, D-LAW-3).
func TestCoreGrammarHoldsNoBoxWord(t *testing.T) {
	var cli CLI
	parser, err := kong.New(&cli, kong.Name("charly"), kong.Exit(func(int) {}))
	if err != nil {
		t.Fatalf("kong.New on the core grammar: %v", err)
	}
	for _, child := range parser.Model.Children {
		if child.Name == "box" {
			t.Fatalf("core's grammar declares a %q command; the word belongs to the plugin serving subcommand:box", child.Name)
		}
	}
}
