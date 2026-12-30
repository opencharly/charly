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

// pluginCommand is a command a plugin of the project serves: its word, the grammar that takes its arguments,
// and the plugin the word resolves to.
type pluginCommand struct {
	commandServing
	word   string
	holder any // *struct{ <Word> *struct{ Args []string } }
}

// typedName is the name a person types for the command of a word: a word is snake_case (D-NAME-2), and the
// command line writes each `_` of it `-`, as `release-package` for `release_package`.
func typedName(word string) string { return strings.ReplaceAll(word, "_", "-") }

// pluginCommands is the grammar of every command a user can type in the project, and each command by its
// typed name. What follows the word is read by the definition of the command (call), and by the plugin itself where that
// is a list `args`. No plugin is started for the grammar.
func pluginCommands(served map[string]commandServing) (kong.Plugins, map[string]pluginCommand) {
	grammar, commands := make(kong.Plugins, 0, len(served)), map[string]pluginCommand{}
	for _, word := range slices.Sorted(maps.Keys(served)) {
		c := pluginCommand{commandServing: served[word], word: word, holder: commandHolder(word)}
		commands[typedName(word)] = c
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
		Tag: reflect.StructTag(fmt.Sprintf(`cmd:"" passthrough:"" name:%q help:%q`, typedName(word), undescribed(word))),
	}})).Interface()
}

// undescribed says what a command is whose definition does not.
func undescribed(word string) string { return typedName(word) + ", a command of a plugin" }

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
	name, _, _ := strings.Cut(parsed, " ")
	c, ok := commands[name]
	return c, ok
}

// dispatchCommand runs a command on the plugin that serves it, in the project of ctx.
func dispatchCommand(ctx context.Context, c pluginCommand, format string) error {
	if c.Err != nil {
		return fmt.Errorf("command %q %w", typedName(c.word), c.Err)
	}
	call, err := c.call(format)
	if err != nil {
		return err
	}
	if call.Help != "" {
		_, err := fmt.Fprint(os.Stdout, call.Help)
		return err
	}
	return c.run(ctx, call)
}

// run calls the plugin of the command, in the project of ctx and in a call that ends with ctx, and at the command's own
// deadline. The plugin reaches core through its host service wherever it runs. The project is loaded before the plugin
// starts, because the call names it. A project that does not load does not stop the command: the rows that need the
// project say why it did not load, and a command that repairs a project has to run in it.
func (c pluginCommand) run(ctx context.Context, call commandCall) error {
	project := projectOf(ctx)
	if project.dir == "" {
		return fmt.Errorf("command %q: %w", typedName(c.word), project.unread)
	}
	project.load(ctx)
	prov, err := providerIn(ctx, c.Plugin, ClassCommand, c.word)
	if err != nil {
		return fmt.Errorf("command %q: %w", typedName(c.word), err)
	}
	params, err := commandRunParams(c.word, call, project.dir)
	if err != nil {
		return err
	}
	// The deadline is that of the call: building and starting the plugin is no part of it (D-PROTO-8).
	ctx, cancel := context.WithTimeout(ctx, call.Row.Deadline)
	defer cancel()
	if identity, mutates := call.mutatedDeployment(); mutates {
		held, release, err := holdDeployment(ctx, identity)
		if err != nil {
			return fmt.Errorf("command %q: %w", typedName(c.word), err)
		}
		defer func() { _ = release() }()
		ctx = held
	}
	calls := func() error {
		_, err := callProvider(ctx, prov, opRun, "", params)
		return err
	}
	if call.Row.Interactive {
		err = typedKeys.during(ctx, calls)
	} else {
		err = calls()
	}
	if err != nil {
		return fmt.Errorf("command %q: %w", typedName(c.word), err)
	}
	return nil
}

// call is what the command line says after the word of the command, read by its definition. No command starts whose
// definition does not have it (D-CLI-8). format is the form asked for before the word.
func (c pluginCommand) call(format string) (commandCall, error) {
	name := typedName(c.word)
	definition, err := definedCommand(c.Plugin, c.word)
	if err != nil {
		return commandCall{}, err
	}
	call := commandCall{Config: spec.Opaque{"args": append([]string{}, c.args()...)}, Row: &definition.Open} // without arguments an empty list, never null
	if len(definition.Rows) > 0 {
		if call, err = definition.read(c.args()); err != nil {
			return call, fmt.Errorf("command %q: %w (`charly %s --help` says what it takes)", name, err, name)
		}
	}
	if call.Format == "" {
		call.Format = format
	}
	return call, nil
}

// commandHelp prints the help charly gives for `--help` before the command word: that of a command by its definition, and
// in the list of the commands what each definition says it is (D-SCH-4). A definition that is a list `args` says nothing
// to a person: its plugin has the help.
func commandHelp(commands map[string]pluginCommand) kong.HelpPrinter {
	read := func(node *kong.Node) (commandDefinition, bool) {
		c, ok := commands[node.Name]
		if !ok || c.Err != nil {
			return commandDefinition{}, false
		}
		definition, err := definedCommand(c.Plugin, c.word)
		return definition, err == nil && len(definition.Rows) > 0
	}
	return func(options kong.HelpOptions, ctx *kong.Context) error {
		if asked := ctx.Selected(); asked != nil {
			if definition, ok := read(asked); ok {
				_, err := fmt.Fprint(ctx.Stdout, definition.help(nil))
				return err
			}
			return kong.DefaultHelpPrinter(options, ctx)
		}
		for _, node := range ctx.Model.Children {
			if definition, ok := read(node); ok {
				node.Help = definition.Summary
			}
		}
		return kong.DefaultHelpPrinter(options, ctx)
	}
}

// commandRunParams is the #RunInput of a command: its arguments, the directory it runs in and the root of the
// project that is in. The plugin runs elsewhere, so it knows neither by itself (D-PROTO-16).
func commandRunParams(word string, call commandCall, directory string) ([]byte, error) {
	root, err := projectRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("command %q: %w", typedName(word), err)
	}
	input := spec.RunInput{Config: call.Config, Directory: spec.Directory(directory), Repo_root: spec.Directory(root)}
	if call.Format != outputFormats[0] { // the default goes unsaid: a plugin from before the field refuses it (D-PLUG-9)
		input.Format = call.Format
	}
	return json.Marshal(input)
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
