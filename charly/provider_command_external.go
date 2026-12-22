package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/opencharly/spec/spec"
)

// pluginCommand is a command a plugin of the project serves: its word as it is typed, the grammar that takes
// its arguments, and the plugin the word resolves to.
type pluginCommand struct {
	commandServing
	word   string
	holder any // *struct{ <Word> *struct{ Args []string } }
}

// pluginCommands is the grammar of every command a user can type in the project, and each command by its
// word. The plugin parses its own arguments, so everything after the word is its own, `--help` too, and an
// option of charly itself stands before the word. No plugin is started for the grammar.
func pluginCommands(project *projectRegistry) (kong.Plugins, map[string]pluginCommand) {
	served := project.commands()
	grammar, commands := make(kong.Plugins, 0, len(served)), map[string]pluginCommand{}
	for _, word := range slices.Sorted(maps.Keys(served)) {
		c := pluginCommand{commandServing: served[word], word: word, holder: commandHolder(word)}
		commands[word] = c
		grammar = append(grammar, c.holder)
	}
	return grammar, commands
}

func commandHolder(word string) any {
	arguments := reflect.StructOf([]reflect.StructField{{
		Name: "Args", Type: reflect.TypeFor[[]string](),
		Tag: `arg:"" optional:"" help:"the arguments of the command"`,
	}})
	return reflect.New(reflect.StructOf([]reflect.StructField{{
		Name: exportedCommandField(word), Type: reflect.PointerTo(arguments),
		Tag: reflect.StructTag(fmt.Sprintf(`cmd:"" passthrough:"" name:%q help:%q`, word, word+", a command of a plugin")),
	}})).Interface()
}

// args are the arguments the command line gave the command.
func (c pluginCommand) args() []string {
	written := reflect.ValueOf(c.holder).Elem().Field(0)
	if written.IsNil() {
		return nil
	}
	return written.Elem().Field(0).Interface().([]string)
}

// typedCommand is the command of a plugin the parsed command line names, if it names one.
func typedCommand(parsed string, commands map[string]pluginCommand) (pluginCommand, bool) {
	word, _, _ := strings.Cut(parsed, " ")
	c, ok := commands[word]
	return c, ok
}

// dispatchCommand runs a command on the plugin that serves it, which reaches core through its host service
// wherever it runs. The project is loaded first, because the call names it. A project that does not load
// does not stop the command: the rows that need the project say why it did not load, and a command that
// repairs a project has to run in it.
func dispatchCommand(c pluginCommand) error {
	if c.Err != nil {
		return fmt.Errorf("command %q %w", c.word, c.Err)
	}
	_, _ = thisLoad()
	ctx := context.Background()
	prov, err := providerIn(ctx, c.Plugin, ClassCommand, c.word)
	if err != nil {
		return fmt.Errorf("command %q: %w", c.word, err)
	}
	params, err := commandRunParams(c)
	if err != nil {
		return err
	}
	if _, err := callProvider(ctx, prov, opRun, "", params); err != nil {
		return fmt.Errorf("command %q: %w", c.word, err)
	}
	return nil
}

// commandRunParams is the #RunInput of a command: its arguments, the directory it runs in and the root of the
// project that is in. The plugin runs elsewhere, so it knows neither by itself (D-PROTO-16).
func commandRunParams(c pluginCommand) ([]byte, error) {
	directory, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("command %q: %w", c.word, err)
	}
	root, err := projectRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("command %q: %w", c.word, err)
	}
	return json.Marshal(spec.RunInput{
		Config:    spec.Opaque{"args": append([]string{}, c.args()...)}, // without arguments an empty list, never null
		Directory: spec.Directory(directory),
		Repo_root: spec.Directory(root),
	})
}

// exportedCommandField makes an exported (capitalized, alnum-only) Go field name from a
// command word so reflect.StructOf accepts it (Kong requires exported fields); the `name:`
// tag carries the real CLI word, so the field name itself is never user-visible.
//
// The export guarantee is unconditional, and it has to be: reflect.StructOf PANICS on an
// unexported field name, and this runs while main() builds the grammar, so a
// single command word that failed the guarantee would not degrade one command — it would abort
// the whole binary before any command could run. Capitalizing the first byte only WORKS for a
// leading letter; a word beginning with a digit or an underscore (`__feature-box`, the hidden
// bridge leaf `charly box feature run` forwards) sanitizes to `__feature_box`, whose first byte
// is unchanged by ToUpper. Such a word gets a `Cmd` prefix, which no ToUpper-of-a-letter result
// can collide with beyond the collisions the sanitizer already allows.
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
