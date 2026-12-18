package main

import (
	"maps"
	"testing"

	"github.com/alecthomas/kong"
)

// TestCoreGrammarHoldsNoBoxWord proves core's own grammar carries no `box` command: the word
// belongs to the plugin that serves `subcommand:box` (DESIGN D-PLUG-1, D-LAW-3), so a core field
// of that name would collide with it.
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

// TestPluginServedBoxWordParsesWithoutCollision proves a prescanned top-level `box` word — what a
// project declaring `subcommand:box` registers — joins the grammar and parses `box validate`,
// where a core `box` command made kong.Parse panic with `duplicate command name "box"`.
func TestPluginServedBoxWordParsesWithoutCollision(t *testing.T) {
	declaredDeployMu.Lock()
	saved := maps.Clone(declaredExternalCommand)
	declaredDeployMu.Unlock()
	t.Cleanup(func() {
		declaredDeployMu.Lock()
		declaredExternalCommand = saved
		declaredDeployMu.Unlock()
	})

	registerDeclaredExternalCommand("box", "")
	topCmds, _, _ := collectExternalCommandPlugins()

	var cli CLI
	cli.Plugins = topCmds
	parser, err := kong.New(&cli, kong.Name("charly"), kong.Exit(func(int) {}))
	if err != nil {
		t.Fatalf("the grammar with a plugin-served box word does not build: %v", err)
	}
	ctx, err := parser.Parse([]string{"box", "validate"})
	if err != nil {
		t.Fatalf("`box validate` does not parse against the plugin-served word: %v", err)
	}
	if got := ctx.Command(); got != "box <args>" && got != "box" {
		t.Fatalf("`box validate` selected %q, want the plugin-served box command", got)
	}
}
