package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/transport"
)

// TestExternalCommandExecPlan: the arguments of a command, flags included, reach its program as they are, and the
// program gets the environment that assertCommandEnv states.
func TestExternalCommandExecPlan(t *testing.T) {
	const word, program = "zzexeccmd", "/fake/plugins/zzexeccmd"
	// The D-PROTO-2 socket variables: with one of them the program would serve a plugin and not run the command.
	t.Setenv(transport.PluginSocketEnv, "/tmp/fake-plugin.sock")
	t.Setenv(transport.HostSocketEnv, "/tmp/fake-host.sock")
	// A charly that a plugin called inherits both of these.
	t.Setenv("CHARLY_BIN", "/tmp/other-charly")
	t.Setenv("CHARLY_COMMAND_WORD", "other")
	setCommandPrograms(t, map[string]string{word: program, "zzother": "/fake/plugins/zzother"})

	var cli CLI
	var commands map[string]externalCommand
	cli.Plugins, commands = collectExternalCommands()
	parser, err := kong.New(&cli, kong.Name("charly"))
	if err != nil {
		t.Fatalf("kong.New with the commands of the plugin directories: %v", err)
	}
	for _, args := range [][]string{nil, {"nodes", "--wide"}} {
		ctx, err := parser.Parse(append([]string{word}, args...))
		if err != nil {
			t.Fatalf("kong.Parse %s %v: %v", word, args, err)
		}
		c, ok := commands[commandPathKey(ctx.Command())]
		if !ok {
			t.Fatalf("no command for the path %q", ctx.Command())
		}
		argv, env := externalCommandExecPlan(c)
		if want := append([]string{program}, args...); !slices.Equal(argv, want) {
			t.Fatalf("argv = %q, want %q", argv, want)
		}
		assertCommandEnv(t, env, word)
	}
}

// assertCommandEnv checks commandExecEnv stripped the two D-PROTO-2 socket variables (so the
// fork/exec'd plugin runs in CLI mode, not serve mode — transport.IsServeMode), and holds CHARLY_BIN and
// CHARLY_COMMAND_WORD once, each with the value of this process.
func assertCommandEnv(t *testing.T, env []string, word string) {
	t.Helper()
	pluginSock := transport.PluginSocketEnv + "="
	hostSock := transport.HostSocketEnv + "="
	var bins, words []string
	for _, e := range env {
		if strings.HasPrefix(e, pluginSock) || strings.HasPrefix(e, hostSock) {
			t.Fatalf("env must NOT carry a plugin transport socket variable (the plugin would enter serve mode): %q", e)
		}
		if strings.HasPrefix(e, "CHARLY_BIN=") {
			bins = append(bins, e)
		}
		if strings.HasPrefix(e, "CHARLY_COMMAND_WORD=") {
			words = append(words, e)
		}
	}
	// A program reads the first value of a variable, so an inherited one must not stand before this process's own.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CHARLY_BIN=" + exe}; !slices.Equal(bins, want) {
		t.Fatalf("CHARLY_BIN: got %q, want %q", bins, want)
	}
	if want := []string{"CHARLY_COMMAND_WORD=" + word}; !slices.Equal(words, want) {
		t.Fatalf("CHARLY_COMMAND_WORD: got %q, want %q", words, want)
	}
}

// TestExportedCommandField_AlwaysExported: reflect.StructOf panics on a field name that is not exported, and it runs
// in main() for every command. So the name of any word must start with an upper-case letter.
func TestExportedCommandField_AlwaysExported(t *testing.T) {
	cases := []string{"__feature-box", "_leading-underscore", "9lives", "feature-box", "box", "x"}
	for _, word := range cases {
		got := exportedCommandField(word)
		if got == "" {
			t.Fatalf("exportedCommandField(%q) = empty", word)
		}
		if c := got[0]; c < 'A' || c > 'Z' {
			t.Errorf("exportedCommandField(%q) = %q — first byte %q is not an uppercase letter, so reflect.StructOf rejects the field as unexported", word, got, string(c))
		}
		_ = newExternalCommand(word) // reflect.StructOf takes the name
	}
}
