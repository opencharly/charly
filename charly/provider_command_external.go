package main

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"syscall"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/transport"
)

// externalCommandDispatch pairs an OUT-OF-PROCESS command word with the dynamic Kong holder
// struct kong.Parse fills, so the parsed pass-through args can be read and forwarded to the
// plugin AFTER parsing. Built by collectExternalCommandPlugins; consulted in main once
// kong.Parse has run. A command is dispatched by RESOLVING its plugin binary by word and
// syscall.Exec'ing it (dispatchExternalCommand) — charly becomes the plugin, which then
// inherits charly's terminal stdio/TTY natively (the whole point of the fork/exec seam).
type externalCommandDispatch struct {
	word string // the command word: keys the binary resolve
	// holder is the Kong grammar of the command: one level of declared subcommands, if there are any, and the rest
	// of the arguments as they are. Only the tests declare subcommands.
	holder      any
	field       string                   // the exported holder field name (Kong needs exported fields)
	subcommands []climodel.CLISubcommand // non-empty => the NESTED holder shape; empty => the flat shape
}

// collectExternalCommandPlugins builds a Kong subcommand for every top-level command of a program outside this
// binary. Kong cannot call it, so dispatchExternalCommand does, after the parse; the table is keyed by the
// command's word. It is empty when no plugin directory declares a command.
func collectExternalCommandPlugins() (topLevel kong.Plugins, table map[string]externalCommandDispatch) {
	table = map[string]externalCommandDispatch{}
	seen := map[string]bool{} // command words already given a holder
	// The commands of registered providers, of which this binary has none. One under a parent has no command of core to stand under, so it gets
	// no place in the grammar.
	for _, p := range providerRegistry.allProviders() {
		if p.Class() != ClassCommand {
			continue
		}
		if _, builtin := p.(CommandProvider); builtin {
			continue // not a program outside this binary; there is none
		}
		if commandParentOf(p) != "" {
			continue
		}
		word := p.Reserved()
		field := exportedCommandField(word)
		var subs []climodel.CLISubcommand
		if sc, ok := p.(commandSubcommandCarrier); ok {
			subs = sc.declaredSubcommands()
		}
		holder := externalCommandHolder(word, field, subs)
		d := externalCommandDispatch{word: word, holder: holder, field: field, subcommands: subs}
		seen[providerIdentity(p)] = true
		topLevel = append(topLevel, holder)
		table[word] = d
	}
	// The commands of the plugin directories. Their subcommands are not known, so the plugin parses them.
	for identity, parent := range declaredExternalCommandIdentities() {
		class, word, _, ok := splitCapability(identity)
		if !ok || class != ClassCommand || seen[identity] || parent != "" {
			continue
		}
		field := exportedCommandField(word)
		holder := externalCommandHolder(word, field, nil)
		d := externalCommandDispatch{word: word, holder: holder, field: field}
		seen[identity] = true
		topLevel = append(topLevel, holder)
		table[word] = d
	}
	return topLevel, table
}

// commandSubcommandCarrier is a command provider that declares its own subcommands, by name and help text, so
// `--help` can list them. This binary has none.
type commandSubcommandCarrier interface {
	Provider
	declaredSubcommands() []climodel.CLISubcommand
}

// commandPathKey cuts the trailing " <args>" off the path that Kong renders: "box <args>" gives
// "box".
func commandPathKey(kongCommand string) string {
	return strings.TrimSuffix(kongCommand, " <args>")
}

// resolveCommandDispatch finds the entry of a command path, and the subcommand to put before the arguments.
// Subcommands are one level deep, so it tries the path, and then the path without its last word.
func resolveCommandDispatch(kongCommand string, table map[string]externalCommandDispatch) (externalCommandDispatch, string, bool) {
	path := commandPathKey(kongCommand)
	if d, ok := table[path]; ok {
		return d, "", true
	}
	if idx := strings.LastIndex(path, " "); idx >= 0 {
		if d, ok := table[path[:idx]]; ok {
			return d, path[idx+1:], true
		}
	}
	return externalCommandDispatch{}, "", false
}

// externalCommandHolder builds the Kong grammar of one command: its arguments as they are, or one named child
// for each declared subcommand.
func externalCommandHolder(word, field string, subcommands []climodel.CLISubcommand) any {
	bodyType := passthroughArgsType()
	if len(subcommands) > 0 {
		bodyType = nestedSubcommandType(subcommands)
	}
	holderType := reflect.StructOf([]reflect.StructField{
		{
			Name: field,
			Type: reflect.PointerTo(bodyType),
			Tag:  reflect.StructTag(fmt.Sprintf(`cmd:"" name:%q help:%q`, word, word+" (out-of-process command plugin)")),
		},
	})
	return reflect.New(holderType).Interface()
}

// passthroughArgsType is the pass-through Args leaf every command holder bottoms out in — the flat
// holder's own body, or one declared subcommand's body under the F-CLI-NEST nested shape.
func passthroughArgsType() reflect.Type {
	return reflect.StructOf([]reflect.StructField{
		{
			Name: "Args",
			Type: reflect.TypeOf([]string{}),
			Tag:  `arg:"" optional:"" passthrough:"" help:"arguments forwarded to the command plugin"`,
		},
	})
}

// nestedSubcommandType builds one Kong command for each declared subcommand. A hidden one can be called and is
// not listed.
func nestedSubcommandType(subcommands []climodel.CLISubcommand) reflect.Type {
	fields := make([]reflect.StructField, 0, len(subcommands))
	for _, sc := range subcommands {
		tag := fmt.Sprintf(`cmd:"" name:%q help:%q`, sc.Name, sc.Help)
		if sc.Hidden {
			tag += ` hidden:""`
		}
		fields = append(fields, reflect.StructField{
			Name: exportedCommandField(sc.Name),
			Type: reflect.PointerTo(passthroughArgsType()),
			Tag:  reflect.StructTag(tag),
		})
	}
	return reflect.StructOf(fields)
}

// dispatchCommand runs a parsed command: the program of its plugin replaces this process, with its terminal.
// sub is the declared subcommand resolveCommandDispatch recovered, or "" where the command declares none.
func dispatchCommand(d externalCommandDispatch, sub string) error {
	return dispatchExternalCommand(d, sub)
}

// dispatchExternalCommand replaces this process with the command's program, so the program has the terminal.
// It returns only when the program cannot be started.
func dispatchExternalCommand(d externalCommandDispatch, sub string) error {
	bin, argv, env, err := externalCommandExecPlan(d, sub)
	if err != nil {
		return err
	}
	if err := syscall.Exec(bin, argv, env); err != nil {
		return fmt.Errorf("command %q: exec %s: %w", d.word, bin, err)
	}
	return nil // unreachable: syscall.Exec replaced the process image
}

// externalCommandExecPlan is the testable half of dispatchExternalCommand (the syscall.Exec
// itself replaces the process image and cannot be unit-tested): it reads the pass-through args
// out of the kong-populated holder, resolves the plugin binary by word, and builds the exec
// argv (binary + args) and env (charly's environ minus the plugin transport socket variables, plus
// CHARLY_BIN and CHARLY_COMMAND_WORD).
func externalCommandExecPlan(d externalCommandDispatch, sub string) (bin string, argv, env []string, err error) {
	args := externalCommandArgs(d, sub)
	bin, err = resolveCommandPluginBinary(d.word)
	if err != nil {
		return "", nil, nil, err
	}
	argv = append([]string{bin}, args...)
	env = commandExecEnv(d.word)
	return bin, argv, env, nil
}

// externalCommandArgs reads the kong-populated pass-through Args out of the dynamic holder
// struct by reflection. For the flat holder (sub == ""), that's the field's own Args slice. For
// the F-CLI-NEST nested holder, sub names WHICH declared child Kong selected — its Args slice is
// read one level deeper and the child's own NAME is prepended (dispatchCommand/the plugin's own
// internal Kong parse expects "<subcommand> <its args...>", exactly like the flat pass-through
// case forwards "<whatever the user typed>" verbatim). Returns nil when no args were supplied.
func externalCommandArgs(d externalCommandDispatch, sub string) []string {
	cmdField := reflect.ValueOf(d.holder).Elem().FieldByName(d.field)
	if !cmdField.IsValid() || cmdField.IsNil() {
		return nil
	}
	container := cmdField.Elem()
	if sub == "" {
		if a, ok := container.FieldByName("Args").Interface().([]string); ok {
			return a
		}
		return nil
	}
	childField := container.FieldByName(exportedCommandField(sub))
	if !childField.IsValid() || childField.IsNil() {
		return []string{sub}
	}
	var childArgs []string
	if a, ok := childField.Elem().FieldByName("Args").Interface().([]string); ok {
		childArgs = a
	}
	return append([]string{sub}, childArgs...)
}

// resolveCommandPluginBinary returns the program of the plugin that serves a command, which discoverBakedPluginWords found.
func resolveCommandPluginBinary(word string) (string, error) {
	identity := providerKey(ClassCommand, word, "")
	if bin := bakedPluginBinaries[identity]; bin != "" {
		return bin, nil
	}
	return "", fmt.Errorf("command %q: no plugin beside this binary serves it", identity)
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
// The export guarantee is unconditional, and it has to be: reflect.StructOf PANICS on an
// unexported field name, and this runs inside collectExternalCommandPlugins during main(), so a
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
