package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"syscall"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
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
	// holder is *struct{ <field> *struct{ Args []string } } (the flat pass-through shape) when
	// subcommands is empty, or *struct{ <field> *struct{ <Child1> *struct{Args []string} `cmd:""...`; ... } }
	// (F-CLI-NEST — one level of DECLARED subcommands, each still ending in a pass-through leaf)
	// when it isn't.
	holder      any
	field       string                   // the exported holder field name (Kong needs exported fields)
	subcommands []climodel.CLISubcommand // non-empty => the NESTED holder shape; empty => the flat shape
}

// collectExternalCommandPlugins builds a dynamic Kong subcommand for every OUT-OF-PROCESS
// command — a ClassCommand that is NOT a builtin CommandProvider (the builtin ones contribute
// a static KongCommand()). reflect.StructOf cannot attach methods, so a dynamic command has no
// Run() handler and Kong's ctx.Run() cannot dispatch it; these are dispatched MANUALLY
// post-parse via dispatchExternalCommand. Returns the holder structs for kong.Plugins embedding
// on the CLI root, plus the dispatch table keyed by the command's OWN registered word ("vm") —
// NOT the full Kong-rendered path a
// declared subcommand may extend by one more token; resolveCommandDispatch (main.go) is what
// strips that extra token back off at lookup time. TWO sources, unioned:
//   - (a) an already-CONNECTED external command provider in the registry (the eager path —
//     uncommon, since command plugins are never connected for dispatch; carries the
//     commandSubcommandCarrier catalog);
//   - (b) a PRESCANNED command word (prescanProjectCommandWords, run in main before kong.Parse)
//     — the common path: a TOP-LEVEL grammar holder with no declared subcommands (no Describe has
//     run yet to learn any).
//
// Empty (no external commands) when the project declares no command plugins — the grammar is
// then byte-for-byte the builtin set.
func collectExternalCommandPlugins() (topLevel kong.Plugins, table map[string]externalCommandDispatch) {
	table = map[string]externalCommandDispatch{}
	seen := map[string]bool{} // command words already given a holder
	// (a) already-registered external command providers (rare at dispatch time). A capability
	// that names a parent has no core command to nest under, so it gets no grammar word.
	for _, p := range providerRegistry.allProviders() {
		if p.Class() != ClassCommand {
			continue
		}
		if _, builtin := p.(CommandProvider); builtin {
			continue // builtin commands use their static, compiled-in KongCommand()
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
	// (b) prescanned command words — TOP-LEVEL holders, no declared subcommands (no Describe has
	// run yet); the connect stays deferred to dispatch. A prescanned capability that names a parent
	// (the manifest's three-segment `command:<word>:<parent>` form) has no core command to nest
	// under, so it gets no grammar word.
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

// commandSubcommandCarrier is an optional refinement of a ClassCommand Provider (F-CLI-NEST): it
// DECLARES its own one-level-deep CLI subcommand catalog (a name+help pair per child), advertised
// over Describe via ProvidedCapability.Subcommands. collectExternalCommandPlugins uses it to build
// a REAL nested Kong grammar — a named `cmd:""` child per entry, each still ending in a pass-through
// Args leaf — in place of the opaque `[<args>...]` holder every OTHER command-class capability
// gets, restoring both `--help` fidelity and `charly __cli-model` (MCP) leaf discoverability for
// the declared children. Promoted onto both provider placements via capMeta embedding; a capability
// that declares no subcommands (or a prescanned-but-unconnected external command, before any
// Describe has run) keeps today's flat holder unchanged.
type commandSubcommandCarrier interface {
	Provider
	declaredSubcommands() []climodel.CLISubcommand
}

// commandPathKey strips the trailing " <args>" placeholder Kong renders for a command's
// deepest pass-through Args leaf, yielding the command PATH Kong actually parsed:
// "examplecmd <args>" → "examplecmd"; "check kube <args>" → "check kube";
// "check live <args>" → "check live" (F-CLI-NEST: "live" is a DECLARED subcommand of "check", one
// token deeper than the "check" entry collectExternalCommandPlugins registered in the dispatch
// table — resolveCommandDispatch is what strips that extra token back off).
func commandPathKey(kongCommand string) string {
	return strings.TrimSuffix(kongCommand, " <args>")
}

// resolveCommandDispatch resolves a Kong-rendered command path (via ctx.Command(), e.g.
// "check <args>", "check live <args>", "box list <args>", or "box list boxes <args>") to its
// registered externalCommandDispatch entry plus the declared-subcommand NAME (if any) that must be
// PREPENDED to the args forwarded to the plugin. A subcommand catalog (F-CLI-NEST) is declared
// exactly ONE level deep, so at most one extra path token can separate the capability's own
// registered table key from the fully-rendered path: try the path as-is first (the flat holder with
// no declared subcommands); if that misses, drop the LAST token (the selected child's name) and retry — a hit there means the
// dropped token is the child to prepend.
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

// externalCommandHolder builds a Kong command holder for one out-of-process (or compiled-in
// dynamic-dispatch) command:
//
//	*struct{ <Field> *struct{ Args []string `arg:"" passthrough:""` } `cmd:"" name:"<word>"` }
//
// When subcommands is non-empty (F-CLI-NEST), the inner struct is instead a NAMED child per
// declared entry — each STILL ending in its own pass-through Args leaf, so the plugin's real
// internal flag/positional shape beneath any one child stays invisible to the host exactly like
// today's flat holder; only the CHILD NAMING becomes real, which is what makes it a genuine Kong
// `cmd:""` node (shows in `--help`, walkable by `charly __cli-model`) instead of an opaque
// passthrough. The plugin parses its own flags beyond that (its CLI grammar owns that contract),
// so the core needs no per-flag knowledge here either way.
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

// nestedSubcommandType builds the F-CLI-NEST inner struct: one named `cmd:""` field per declared
// subcommand, each a pointer to its own pass-through Args leaf. A HIDDEN declared subcommand
// (Hidden, e.g. the iterate harness's `charly check run-local` re-exec) is still rendered as a REAL
// Kong `cmd:""` child — so it DISPATCHES — but tagged `hidden:""` so `--help` and the CLI model
// (MCP tool surface) keep it invisible, byte-identical to the `hidden:""` tag on the plugin's own
// grammar struct field (F-CLI-NEST hidden-but-reachable).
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

// commandRunParams builds the opRun envelope a command dispatch sends to its provider — the ONE
// construction shared by both placements (R2), so a compiled-in and an out-of-process command candy
// receive byte-identical params.
func commandRunParams(d externalCommandDispatch, sub string) ([]byte, error) {
	// Thread the host spec.HostEnv as DATA on the OpRun envelope (the #200 "threads as DATA, does
	// not anchor a seam" precedent — hostEnvJSON): os.Executable() resolves
	// correctly to the charly binary ONLY when called in-core (R10 bed-found bug #5), so every
	// command plugin receives it verbatim. Class-generic, no provider word (F11-safe):
	// a command that needs it (command:deploy's from-box pod path, which forwards HostEnvJSON into
	// deploy:pod's PodConfigSetupRequest) reads it; the rest ignore the extra key.
	// The first `run` TerminalFrame input_json is #RunInput{config} (DESIGN §4.2): the command's
	// args and the host env as an object under config.
	var hostEnv any
	if raw := hostEnvJSON(); len(raw) > 0 {
		_ = json.Unmarshal(raw, &hostEnv)
	}
	params, err := marshalJSON(spec.RunInput{Config: spec.Opaque{"args": externalCommandArgs(d, sub), "host_env": hostEnv}})
	if err != nil {
		return nil, fmt.Errorf("command %q: marshal args: %w", d.word, err)
	}
	return params, nil
}

// dispatchExternalCommand resolves the command word's plugin binary (baked into the image, or
// host-built from the candy source — the SAME resolver the loader uses) and REPLACES the charly
// process with it via syscall.Exec, forwarding the parsed pass-through args. The plugin runs in
// CLI mode (the plugin transport socket variables are stripped from the env, so it does not
// enter serve mode) and inherits charly's stdin/stdout/stderr/TTY natively — so `charly mcp serve --stdio`
// reaches a real terminal again, every external command gets real stdout/$EDITOR, and the
// plugin BECOMES the process (a deployed `--listen` service has no wrapper and no
// signal-forwarding hop). On success this never returns; only a PRE-exec failure (binary
// missing / build fail / bad env) returns an error.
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
// CHARLY_BIN).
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

// resolveCommandPluginBinary returns the program of the plugin that serves command:<word>: the one beside this
// binary, which discoverBakedPluginWords found.
func resolveCommandPluginBinary(word string) (string, error) {
	identity := providerKey(ClassCommand, word, "")
	if bin := bakedPluginBinaries[identity]; bin != "" {
		return bin, nil
	}
	return "", fmt.Errorf("command %q: no plugin beside this binary serves it", identity)
}

// commandExecEnv is charly's process environment with the D-PROTO-2 socket variables STRIPPED
// (so the fork/exec'd plugin runs in CLI mode, not serve mode — see transport.IsServeMode) plus
// CHARLY_BIN stamped with charly's own executable, so a command plugin that shells BACK to
// charly (the MCP bridge fork/execs `charly __cli-model` + `charly <cmd>`) calls the SAME
// binary that dispatched it, not whatever `charly` is on PATH — matching LocalTransport.
func commandExecEnv(word string) []string {
	pluginSock := transport.PluginSocketEnv + "="
	hostSock := transport.HostSocketEnv + "="
	src := os.Environ()
	env := make([]string, 0, len(src)+1)
	for _, e := range src {
		if strings.HasPrefix(e, pluginSock) || strings.HasPrefix(e, hostSock) {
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
