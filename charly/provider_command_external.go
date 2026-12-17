package main

import (
	"context"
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
	// parent is the command this one NESTS under (CommandParent(), e.g. "box" for `charly box
	// feature`), or "" for a top-level command. Load-bearing at dispatch, not decoration: the
	// registry parks a nested command whose word COLLIDES with a top-level one at
	// "command:<word>:<parent>", so resolving by the plain word alone hands a nested invocation
	// the top-level capability instead (see Registry.resolveCommand).
	parent string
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
// — TOP-LEVEL on the CLI root, or NESTED under a parent command (e.g. `check`) for a provider
// implementing NestedCommandProvider — plus the dispatch table keyed by the command's OWN
// registered PATH ("vm" top-level, "box generate" nested) — NOT the full Kong-rendered path a
// declared subcommand may extend by one more token; resolveCommandDispatch (main.go) is what
// strips that extra token back off at lookup time. TWO sources, unioned:
//   - (a) an already-CONNECTED external command provider in the registry (the eager path —
//     uncommon, since command plugins are never connected for dispatch; carries the
//     NestedCommandProvider parent for grammar nesting AND the commandSubcommandCarrier catalog);
//   - (b) a PRESCANNED command word (prescanProjectCommandWords, run in main before kong.Parse)
//     — the common path: a TOP-LEVEL grammar holder with no declared subcommands (no Describe has
//     run yet to learn any).
//
// Empty (no external commands) when the project declares no command plugins — the grammar is
// then byte-for-byte the builtin set.
func collectExternalCommandPlugins() (topLevel kong.Plugins, nestedByParent map[string]kong.Plugins, table map[string]externalCommandDispatch) {
	nestedByParent = map[string]kong.Plugins{}
	table = map[string]externalCommandDispatch{}
	seen := map[string]bool{} // command words already given a holder
	// (a) already-registered external command providers (rare at dispatch time, but the
	// NestedCommandProvider parent info is needed for grammar nesting).
	for _, p := range providerRegistry.allProviders() {
		if p.Class() != ClassCommand {
			continue
		}
		if _, builtin := p.(CommandProvider); builtin {
			continue // builtin commands use their static, compiled-in KongCommand()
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
		if ncp, ok := p.(NestedCommandProvider); ok {
			if parent := ncp.CommandParent(); parent != "" {
				d.parent = parent // dispatch must resolve the FULL identity (word + parent), never the plain word
				nestedByParent[parent] = append(nestedByParent[parent], holder)
				table[parent+" "+word] = d
				continue
			}
		}
		topLevel = append(topLevel, holder)
		table[word] = d
	}
	// (b) prescanned command words — TOP-LEVEL holders, no declared subcommands (no Describe has
	// run yet). A prescanned NESTED command carries its parent (the manifest's three-segment
	// `command:<word>:<parent>` form), so it nests under that parent's holder exactly like a
	// connected nested command — the prescan learns word AND parent, and the connect stays
	// deferred to dispatch.
	for identity, parent := range declaredExternalCommandIdentities() {
		class, word, _, ok := splitCapability(identity)
		if !ok || class != ClassCommand || seen[identity] {
			continue
		}
		field := exportedCommandField(word)
		holder := externalCommandHolder(word, field, nil)
		d := externalCommandDispatch{word: word, parent: parent, holder: holder, field: field}
		seen[identity] = true
		if parent != "" {
			nestedByParent[parent] = append(nestedByParent[parent], holder)
			table[parent+" "+word] = d
			continue
		}
		topLevel = append(topLevel, holder)
		table[word] = d
	}
	return topLevel, nestedByParent, table
}

// NestedCommandProvider is an optional refinement of a ClassCommand Provider: it nests its
// command UNDER an existing parent command (e.g. `check`) rather than at the CLI root. The
// parent command must embed kong.Plugins for the dynamic subcommand to attach (BoxCmd
// does). Used by the compiled-in command:box plugin —
// `charly box generate`/`new`/`validate`/`pkg` nested under `box` (candy/plugin-box); the check
// verbs kube/spice stay `verb:` providers, a possible future nested-command target.
type NestedCommandProvider interface {
	Provider
	CommandParent() string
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
// registered table key from the fully-rendered path: try the path as-is first (the flat holder, or
// a CommandParent-nested command with no further declared subcommands — unchanged behavior); if
// that misses, drop the LAST token (the selected child's name) and retry — a hit there means the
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

// dispatchCommand routes a parsed dynamic command to its provider, honouring the DECLARED
// interactive flag (F8, opencharly/charly#1006).
//
// THE RULE, and it is data-driven rather than placement-driven:
//
//   - a command that DECLARED it needs a real terminal (capMeta.interactive — `shell`,
//     `logs -f`, `mcp serve --stdio`) keeps the process-replacing EXEC lane:
//     dispatchExternalCommand syscall.Exec's the plugin, the child BECOMES the process and
//     inherits charly's stdin/stdout/stderr/TTY, and the plugin's own CLI face is the program;
//   - EVERY other command dispatches over its provider's Invoke(opRun) lane, with the host
//     reverse channel attached — in-proc through hostInProcCtx(), out-of-process through
//     *grpcProvider.InvokeWithHostReverse — so the same handler in either placement reaches the
//     host REGISTRY (InvokeProvider / HostBuild / DescribeProvider) identically.
//
// Before this, the placement alone decided: a compiled-in command ran in-proc and an
// out-of-process one ALWAYS syscall.Exec'd. That made the placement VISIBLE in exactly the case
// it must not be — an out-of-process command whose handler needs the host ran in CLI mode with no
// host at all, so every InvokeProvider from it died `no host executor`, and
// `charly pipeline run <entity>` could not reach ANY workflow engine (opencharly/charly#1006).
// The `--dry-run` control localised it to this leg: resolution + lowering need no host and
// passed; only the dispatch leg failed. The spec's ProvidedCapability.interactive comment
// documents exactly this division, and charly had never read the flag.
//
// The RESOLVE-BEFORE-DECIDE leg exists because a command dispatch runs BEFORE any project load
// (main dispatches straight from the parsed grammar), so a baked/welded plugin's providers are
// registered only if something already connected them. Running the project's declared-plugin
// connect pre-pass (connectDeclaredKindPlugins — the SAME depth-0 pass the loader's Boundary runs,
// idempotent and guarded against re-entry) registers a plugin the project's own KINDS require,
// which is how a front-end that BOTH serves `kind:<word>` and exposes `command:<word>` becomes
// resolvable here. A command plugin serving no kind is never connected by it and stays on the
// exec lane, so `charly mcp serve --stdio` and friends are untouched.
//
// sub is the declared-subcommand NAME resolveCommandDispatch recovered ("" for the flat case, or a
// CommandParent nesting with no further declared subcommands).
func dispatchCommand(d externalCommandDispatch, sub string) error {
	prov, ok := providerRegistry.resolveCommand(d.word, d.parent)
	if !ok {
		// Nothing connected this word yet. Give the project's declared-plugin set its one
		// chance to register it, then look again — never a guess, never a fallback that
		// invents a provider that does not exist.
		if len(declaredKindWords()) > 0 {
			connectDeclaredKindPlugins(projectDirPreParse())
			prov, ok = providerRegistry.resolveCommand(d.word, d.parent)
		}
	}
	if !ok {
		// The word is served by nothing we can invoke in this placement: the plugin binary IS
		// the program. This is the lane every command without a compiled-in or connectable
		// provider has always taken.
		return dispatchExternalCommand(d, sub)
	}
	if ic, isCmd := prov.(interface{ InteractiveCommand() bool }); isCmd && ic.InteractiveCommand() {
		return dispatchExternalCommand(d, sub)
	}
	if gp, external := prov.(*grpcProvider); external {
		return dispatchConnectedCommand(gp, d, sub)
	}
	return dispatchInProcCommand(prov, d, sub)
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

// dispatchConnectedCommand runs a CONNECTED out-of-process command through its provider with the
// host reverse channel attached — the out-of-process twin of dispatchInProcCommand. The channel is
// VENUE-LESS by construction (InvokeWithHostReverse): a command dispatch runs no shell on any
// venue; its handler reaches the host REGISTRY, which is what a front-end dispatching a lowered
// pipeline to the workflow engine needs.
func dispatchConnectedCommand(inv *grpcProvider, d externalCommandDispatch, sub string) error {
	params, err := commandRunParams(d, sub)
	if err != nil {
		return err
	}
	if _, err := inv.InvokeWithHostReverse(context.Background(), &Operation{Reserved: d.word, Op: opRun, Params: params}); err != nil {
		return fmt.Errorf("command %q: %w", d.word, err)
	}
	return nil
}

// dispatchInProcCommand forwards a compiled-in command's parsed pass-through args to its in-proc
// provider via Invoke(opRun) — the candy's opRun handler runs in charly's process (it owns
// os.Stdout/Stderr/TTY natively), mirroring the OUT-OF-PROCESS plugin's pass-through `{"args":[…]}`
// envelope (the opRun contract), so a command candy behaves identically in either placement.
func dispatchInProcCommand(prov Provider, d externalCommandDispatch, sub string) error {
	params, err := commandRunParams(d, sub)
	if err != nil {
		return err
	}
	// Thread the in-proc reverse channel so a compiled-in command's Invoke(opRun) can call back
	// HostBuild / InvokeProvider (the command-class analogue of how a compiled-in build/vm-build
	// drive gets its own in-proc reverse channel — candy/plugin-box's dispatchBuild,
	// candy/plugin-vm's resolveVmBuild). Generic: every compiled-in command benefits, so a
	// command plugin can OWN its logic and reach the shared host machinery (e.g. clean's "retention"
	// HostBuild) instead of forwarding the whole command to a hidden `__<cmd>` core handler. The
	// executor carries no venue — a command's HostBuild legs reconstruct their engine host-side.
	ctx := hostInProcCtx()
	if _, err := prov.Invoke(ctx, &Operation{Reserved: d.word, Op: opRun, Params: params}); err != nil {
		return fmt.Errorf("command %q: %w", d.word, err)
	}
	return nil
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
	bin, err = resolveCommandPluginBinary(context.Background(), d.word, d.parent)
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

// resolveCommandPluginBinary returns the provider binary that serves command:<word>. The
// precedence is the loader's — LOCAL CHARLY_REPO_OVERRIDE > baked binary > host build.
//
// A BAKED binary is the enabler for a deployed container (no candy source, no go toolchain):
// discoverBakedPluginWords (run in main) mapped the word to its binary from the .providers
// manifest. But that manifest records class:word ONLY — no repo — so a baked hit alone cannot
// answer "is this plugin's repo served from a local override tree?". The plugin's REPO is
// knowable only from the project's own candy declarations (candy.GetPluginSource() →
// pluginRepoPath), so the project scan runs FIRST and the baked hit is taken only once the seam
// reports no override for that repo. A source-less container has no project: LoadConfig fails
// cheap, no repo is derived, the seam is not asked and the baked hit serves exactly as before —
// the shortcut stays the whole answer for the case it exists for. When the project IS there, the
// override wins — the same rule, LOUD bypass and provenance lines as the loader path.
func resolveCommandPluginBinary(ctx context.Context, word, parent string) (string, error) {
	name, candy, scanErr := projectCommandPluginCandy(word, parent)
	repoPath, srcDir := "", ""
	if candy != nil {
		srcDir = candy.GetSourceDir()
		repoPath = pluginRepoPath(candy.GetPluginSource())
	}
	baked := bakedPluginBinaries[providerKey(ClassCommand, word, parent)]
	identity := providerKey(ClassCommand, word, parent)
	overrideRoot, overridden, err := repoOverrideRootFor(repoPath)
	if err != nil {
		return "", fmt.Errorf("command %q: %w", identity, err)
	}
	if overridden {
		// bypassed = the binary this path would have served absent the override: the .providers
		// manifest hit (the shortcut), or with none the leaf-name hit resolvePluginBinary's baked
		// probe takes. reportPluginServed mirrors the loader path so the exec'd plugin's provenance
		// is logged BEFORE syscall.Exec replaces this process image.
		bypassed := baked
		if bypassed == "" {
			bypassed = bakedPluginBinary(name)
		}
		built, berr := overridePluginBinary(ctx, name, srcDir, repoPath, overrideRoot, bypassed)
		if berr != nil {
			return "", fmt.Errorf("command %q: %w", identity, berr)
		}
		reportPluginServed(name, srcDir, built, overrideRoot)
		return built, nil
	}
	if baked != "" {
		return baked, nil
	}
	// WELDED fallback — the word's plugin is one every native package bakes beside the binary
	// (scripts/host-command-plugins.txt → weldedCommandRefs), but THIS build has no baked
	// .providers manifest: a dev/worktree binary skips the FHS path, and a host may have no
	// package plugin set installed. The project does not have to declare such a word either —
	// on a package install it is served with no project at all — so the pinned ref in the
	// generated welded index is the resolver.
	//
	// It is taken BEFORE the project-scan error arm so a project whose CANDY SCAN fails cannot
	// preempt a welded word. It is NOT project-independent end to end: buildWeldedCommandPlugin
	// still needs a loadable project for its config (the scan that vendors the ref runs over
	// it), so a project-less or unloadable directory reports that load error instead. That is
	// the case a package install covers differently — the baked binary answers there and this
	// leg is never reached.
	// keyed by the WORD: the welded set is top-level-only by construction (a nested welded
	// command would need its parent in the key, and none exists today).
	if ref, ok := weldedCommandRefs[word]; ok {
		bin, werr := buildWeldedCommandPlugin(ctx, identity, word, parent, ref)
		if werr != nil {
			return "", fmt.Errorf("command %q: %w", identity, werr)
		}
		return bin, nil
	}
	if scanErr != nil {
		return "", fmt.Errorf("command %q: %w", identity, scanErr)
	}
	if candy == nil {
		return "", fmt.Errorf("command %q: no plugin candy provides %s in the project", identity, identity)
	}
	bin, _, err := resolvePluginBinary(ctx, srcDir, name, repoPath)
	if err != nil {
		return "", fmt.Errorf("command %q: %w", identity, err)
	}
	return bin, nil
}

// buildWeldedCommandPlugin host-builds the plugin serving a WELDED command word when this
// build has no baked binary for it. `ref` is the PINNED candy ref from the generated welded
// index (scripts/host-command-plugins.txt → weldedCommandRefs).
//
// The mechanism is deliberately the SAME one a project-declared plugin word uses: the ref is
// handed to the project scan as an ExtraCandyRef (so the scan vendors the repo at its pin and
// builds the candy model), the candy that declares the word is found by the SAME
// findCommandPluginCandy predicate, and the binary comes from the SAME resolvePluginBinary
// (build cache / CHARLY_REPO_OVERRIDE / baked probe included). Nothing here is a second
// resolution path — only the source of the ref differs (the welded set rather than the
// project's own candy declarations).
//
// A project is still needed to run the scan (it carries the project's config + local candies),
// so a project-less directory reports the load error and nothing else: on a package install the
// same word is served by the baked binary and never reaches this leg.
func buildWeldedCommandPlugin(ctx context.Context, identity, word, parent, ref string) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve cwd: %w", err)
	}
	proj, err := loadProject(dir)
	if err != nil {
		return "", fmt.Errorf("welded plugin %s: %w", ref, err)
	}
	cfg, err := proj.config()
	if err != nil {
		return "", fmt.Errorf("welded plugin %s: %w", ref, err)
	}
	opts := spec.ResolveOpts{ExtraCandyRefs: []spec.ExtraCandyRef{{Ref: ref}}}
	candyMap, err := proj.scanCandies(cfg, opts)
	if err != nil {
		return "", fmt.Errorf("welded plugin %s: scan candies: %w", ref, err)
	}
	if candyMap == nil {
		return "", fmt.Errorf("welded plugin %s: no candy map for %s", ref, dir)
	}
	name, candy := findCommandPluginCandy(candyMap, word, parent)
	if candy == nil {
		return "", fmt.Errorf("welded plugin %s declares no %s", ref, identity)
	}
	bin, _, err := resolvePluginBinary(ctx, candy.GetSourceDir(), name, pluginRepoPath(candy.GetPluginSource()))
	if err != nil {
		return "", fmt.Errorf("welded plugin %s: %w", ref, err)
	}
	return bin, nil
}

// projectCommandPluginCandy scans the CURRENT project for the plugin candy declaring
// command:<word>: the scanned-set key + the candy, ("", nil) when no candy declares the word, and
// an error only when the project itself could not be read or scanned.
//
// It is the OVERRIDE QUESTION's repo oracle for a command word: the .providers manifest a baked
// hit comes from carries no repo, so the candy's source: declaration is the only thing that can
// name the key the seam is asked about. Its error is surfaced only on the arm that has to BUILD
// from source — a baked hit answers the deployed-container case the shortcut exists for even when
// a project on disk cannot be loaded (a project pinning a schema this binary predates, a missing
// ref), and taking the command away there would be a regression, not a diagnostic.
func projectCommandPluginCandy(word, parent string) (string, spec.CandyReader, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", nil, fmt.Errorf("resolve cwd: %w", err)
	}
	proj, err := loadProject(dir)
	if err != nil {
		return "", nil, fmt.Errorf("load project: %w", err)
	}
	cfg, err := proj.config()
	if err != nil {
		return "", nil, fmt.Errorf("load project: %w", err)
	}
	candyMap, err := proj.scanCandies(cfg, spec.ResolveOpts{})
	if err != nil {
		return "", nil, fmt.Errorf("scan candies: %w", err)
	}
	if candyMap == nil {
		return "", nil, fmt.Errorf("scan candies: no candy map for %s", dir)
	}
	name, candy := findCommandPluginCandy(candyMap, word, parent)
	return name, candy, nil
}

// findCommandPluginCandy returns the scanned-set key + candy of the plugin candy whose
// declaration provides the command identity (word + parent), or ("", nil) if none does.
func findCommandPluginCandy(candies map[string]spec.CandyReader, word, parent string) (string, spec.CandyReader) {
	for name, candy := range candies {
		if candy == nil || !candy.IsPluginCandy() {
			continue
		}
		for _, capability := range candy.GetPluginProviders() {
			if class, w, p, ok := splitCapability(capability); ok && class == ClassCommand && w == word && p == parent {
				return name, candy
			}
		}
	}
	return "", nil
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
