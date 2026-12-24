package main

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/transport"
)

// externalCommand is a command that a program of a plugin directory runs.
type externalCommand struct {
	word   string // the word of the command
	holder any    // the Kong grammar of the command: its arguments as they are
	field  string // the name of the holder's one field (Kong needs exported fields)
}

// collectExternalCommands builds the grammar of every command in commandPrograms, by word. Kong cannot call such
// a command, so main calls runExternalCommand after the parse, with the entry of the table.
func collectExternalCommands() (grammar kong.Plugins, table map[string]externalCommand) {
	table = map[string]externalCommand{}
	for _, word := range slices.Sorted(maps.Keys(commandPrograms)) {
		c := newExternalCommand(word)
		grammar = append(grammar, c.holder)
		table[word] = c
	}
	return grammar, table
}

// commandPathKey cuts the trailing " <args>" off the path that Kong renders: "box <args>" gives
// "box".
func commandPathKey(kongCommand string) string {
	return strings.TrimSuffix(kongCommand, " <args>")
}

// newExternalCommand builds the Kong grammar of one command. The program of the command parses the arguments.
func newExternalCommand(word string) externalCommand {
	field := exportedCommandField(word)
	bodyType := reflect.StructOf([]reflect.StructField{
		{
			Name: "Args",
			Type: reflect.TypeOf([]string{}),
			Tag:  `arg:"" optional:"" passthrough:"" help:"arguments forwarded to the command plugin"`,
		},
	})
	holderType := reflect.StructOf([]reflect.StructField{
		{
			Name: field,
			Type: reflect.PointerTo(bodyType),
			Tag:  reflect.StructTag(fmt.Sprintf(`cmd:"" name:%q help:%q`, word, word+" (out-of-process command plugin)")),
		},
	})
	return externalCommand{word: word, holder: reflect.New(holderType).Interface(), field: field}
}

// runExternalCommand replaces this process with the command's program, so the program has the terminal.
// It returns only when the program cannot be started.
func runExternalCommand(c externalCommand) error {
	argv, env := externalCommandExecPlan(c)
	return fmt.Errorf("command %q: exec %s: %w", c.word, argv[0], syscall.Exec(argv[0], argv, env))
}

// externalCommandExecPlan returns what runExternalCommand starts: the program with its arguments, and its
// environment. A test can call it, because it starts nothing.
func externalCommandExecPlan(c externalCommand) (argv, env []string) {
	return append([]string{commandPrograms[c.word]}, externalCommandArgs(c)...), commandExecEnv(c.word)
}

// externalCommandArgs reads the arguments that Kong put into the holder.
func externalCommandArgs(c externalCommand) []string {
	body := reflect.ValueOf(c.holder).Elem().FieldByName(c.field)
	if body.IsNil() {
		return nil
	}
	return body.Elem().FieldByName("Args").Interface().([]string)
}

// commandExecEnv is the environment of a command's program: this process's own without the socket variables of
// D-PROTO-2, and with CHARLY_BIN naming this executable, so the program calls back to the same charly.
func commandExecEnv(word string) []string {
	pluginSock := transport.PluginSocketEnv + "="
	hostSock := transport.HostSocketEnv + "="
	src := os.Environ()
	env := make([]string, 0, len(src)+1)
	for _, e := range src {
		if strings.HasPrefix(e, pluginSock) || strings.HasPrefix(e, hostSock) ||
			strings.HasPrefix(e, "CHARLY_BIN=") || strings.HasPrefix(e, "CHARLY_COMMAND_WORD=") {
			continue
		}
		env = append(env, e)
	}
	if exe, err := os.Executable(); err == nil {
		env = append(env, "CHARLY_BIN="+exe)
	}
	env = append(env, "CHARLY_COMMAND_WORD="+word)
	return env
}

// exportedCommandField makes an exported (capitalized, alnum-only) Go field name from a
// command word so reflect.StructOf accepts it (Kong requires exported fields); the `name:`
// tag carries the real CLI word, so the field name itself is never user-visible.
//
// reflect.StructOf panics on a name that is not exported, so a word that starts with a digit or an underscore
// gets the prefix `Cmd`: upper case changes only a leading letter.
func exportedCommandField(word string) string {
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, word)
	if clean == "" {
		return "Cmd"
	}
	if !asciiLetter(clean[0]) {
		clean = "Cmd" + clean
	}
	return strings.ToUpper(clean[:1]) + clean[1:]
}

// asciiLetter reports whether c is an ASCII letter — the only first byte strings.ToUpper can turn
// into an EXPORTED Go identifier, which is what exportedCommandField's contract rests on.
func asciiLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
