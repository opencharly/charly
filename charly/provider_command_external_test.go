package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// TestExternalCommandExecPlan_PassthroughArgs proves the external-command FORK/EXEC path: a
// dynamic Kong subcommand built by externalCommandHolder parses a command line, and
// externalCommandExecPlan reads the parsed pass-through args (flags included, via passthrough),
// resolves the plugin binary by word (a baked binary here), and builds the exec argv + env —
// the plan dispatchExternalCommand then hands to syscall.Exec. The env must STRIP the D-PROTO-2
// socket variables (so the plugin runs in CLI mode, not serve mode) and stamp CHARLY_BIN.
func TestExternalCommandExecPlan_PassthroughArgs(t *testing.T) {
	const word = "zzexeccmd"
	assertExternalCommandExecPlan(t, word, "/fake/plugins/"+word,
		[]string{word, "nodes", "--wide"}, []string{"nodes", "--wide"})
}

// TestExternalCommandExecPlan_Udev proves the externalized `charly udev` command rides the
// SAME fork/exec seam: a dynamic Kong holder built for the `udev` word parses `udev generate`,
// externalCommandExecPlan resolves the (baked) plugin-udev binary by word and builds the exec
// argv `<bin> generate` + the CLI-mode env (handshake cookie stripped, CHARLY_BIN stamped).
// This is the externalization gate: `charly udev` resolves to candy/plugin-udev over this path.
func TestExternalCommandExecPlan_Udev(t *testing.T) {
	const word = "udev"
	assertExternalCommandExecPlan(t, word, "/fake/plugins/plugin-"+word,
		[]string{word, "generate"}, []string{"generate"})
}

// (TestExternalCommandExecPlan_Vm does not exist: `charly vm` is a COMPILED-IN command served by
// candy/plugin-vm (command:vm), dispatched IN-PROC, so it is not an example word for this suite. The
// generic external exec-plan mechanism stays covered by the passthrough/udev/tmux/nested cases.)

// assertExternalCommandExecPlan proves an externalized top-level command rides the fork/exec
// seam: a dynamic Kong holder built for the word parses the given argv, externalCommandExecPlan
// resolves the baked plugin binary by word and builds the exec argv (binary ++ pass-through
// args) + a CLI-mode env (handshake cookie stripped, CHARLY_BIN stamped — asserted by
// assertCommandEnv). Shared by the passthrough/udev/vm exec-plan tests (R3).
func assertExternalCommandExecPlan(t *testing.T, word, bakedBin string, parse, wantTail []string) {
	t.Helper()
	// Set the D-PROTO-2 socket variables so the strip is non-trivial (assertCommandEnv checks
	// they are absent from the built exec env — otherwise the plugin would enter serve mode).
	t.Setenv(transport.PluginSocketEnv, "/tmp/fake-plugin.sock")
	t.Setenv(transport.HostSocketEnv, "/tmp/fake-host.sock")
	bakedPluginBinaries[provKey(ClassCommand, word)] = bakedBin
	defer delete(bakedPluginBinaries, provKey(ClassCommand, word))

	field := exportedCommandField(word)
	holder := externalCommandHolder(word, field, nil)
	var cli struct{ kong.Plugins }
	cli.Plugins = kong.Plugins{holder}
	parser, err := kong.New(&cli, kong.Name("charly"))
	if err != nil {
		t.Fatalf("kong.New with dynamic command holder for %q: %v", word, err)
	}
	if _, err := parser.Parse(parse); err != nil {
		t.Fatalf("kong.Parse %v: %v", parse, err)
	}

	d := externalCommandDispatch{word: word, holder: holder, field: field}
	bin, argv, env, err := externalCommandExecPlan(d, "")
	if err != nil {
		t.Fatalf("externalCommandExecPlan: %v", err)
	}
	if bin != bakedBin {
		t.Fatalf("bin = %q, want the baked binary %q", bin, bakedBin)
	}
	want := append([]string{bin}, wantTail...)
	if len(argv) != len(want) {
		t.Fatalf("argv = %v, want %v", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Fatalf("argv[%d] = %q, want %q (full %v)", i, argv[i], want[i], argv)
		}
	}
	assertCommandEnv(t, env, word)
}

// TestExternalCommandHolder_DeclaredSubcommands proves the F-CLI-NEST nested holder shape: a
// command declaring a subcommand catalog gets a REAL named `cmd:""` child per entry (so Kong's own
// `--help` lists them, unlike the opaque flat pass-through), and resolveCommandDispatch +
// externalCommandArgs correctly recover which child was selected plus its own forwarded args —
// restoring both `--help` fidelity and CLI-model (MCP) leaf discoverability for a plugin that
// declares one (candy/plugin-check, candy/plugin-box's "list" word).
func TestExternalCommandHolder_DeclaredSubcommands(t *testing.T) {
	const word = "zzexecdeclared"
	subs := []climodel.CLISubcommand{
		{Name: "live", Help: "run the live check"},
		{Name: "box", Help: "run the box check"},
	}
	field := exportedCommandField(word)
	holder := externalCommandHolder(word, field, subs)

	var cli struct{ kong.Plugins }
	cli.Plugins = kong.Plugins{holder}
	parser, err := kong.New(&cli, kong.Name("charly"))
	if err != nil {
		t.Fatalf("kong.New with nested command holder for %q: %v", word, err)
	}
	kctx, err := parser.Parse([]string{word, "live", "mydeploy"})
	if err != nil {
		t.Fatalf("kong.Parse: %v", err)
	}
	// Kong renders the DECLARED child as a real subcommand node — one token deeper than the
	// registered table key (just the word itself).
	if got, want := kctx.Command(), word+" live <args>"; got != want {
		t.Fatalf("kctx.Command() = %q, want %q", got, want)
	}

	table := map[string]externalCommandDispatch{
		word: {word: word, holder: holder, field: field, subcommands: subs},
	}
	d, sub, ok := resolveCommandDispatch(kctx.Command(), table)
	if !ok {
		t.Fatalf("resolveCommandDispatch(%q) did not resolve", kctx.Command())
	}
	if sub != "live" {
		t.Fatalf("resolveCommandDispatch sub = %q, want %q", sub, "live")
	}
	if got, want := externalCommandArgs(d, sub), []string{"live", "mydeploy"}; !equalStrings(got, want) {
		t.Fatalf("externalCommandArgs(d, %q) = %v, want %v", sub, got, want)
	}
}

// TestExternalCommandHolder_HiddenSubcommand proves F-CLI-NEST hidden-but-reachable at the
// host-grammar level: a DECLARED subcommand with Hidden:true (e.g. check's run-local — the
// iterate harness's `charly check run-local <name> --run-id <id>` re-exec) is still a REAL Kong
// `cmd:""` child, so it PARSES and resolves to its dispatch entry — but nestedSubcommandType tags
// it `hidden:""`, so Kong marks the node Hidden and `--help` (and the CLI model, via
// clireflect.KongLeafToCLILeaf's leaf.Hidden check) keep it invisible, byte-identical to the
// `hidden:""` tag on the plugin's own grammar field.
func TestExternalCommandHolder_HiddenSubcommand(t *testing.T) {
	const word = "zzexechidden"
	subs := []climodel.CLISubcommand{
		{Name: "visible", Help: "shown in help"},
		{Name: "run-local", Help: "hidden machinery", Hidden: true},
	}
	field := exportedCommandField(word)
	holder := externalCommandHolder(word, field, subs)

	var cli struct{ kong.Plugins }
	cli.Plugins = kong.Plugins{holder}
	parser, err := kong.New(&cli, kong.Name("charly"))
	if err != nil {
		t.Fatalf("kong.New with nested command holder for %q: %v", word, err)
	}
	// The hidden child DISPATCHES — the whole point of hidden-but-reachable.
	kctx, err := parser.Parse([]string{word, "run-local", "mybed", "--run-id", "42"})
	if err != nil {
		t.Fatalf("kong.Parse of hidden subcommand: %v", err)
	}
	if got, want := kctx.Command(), word+" run-local <args>"; got != want {
		t.Fatalf("kctx.Command() = %q, want %q", got, want)
	}
	table := map[string]externalCommandDispatch{
		word: {word: word, holder: holder, field: field, subcommands: subs},
	}
	d, sub, ok := resolveCommandDispatch(kctx.Command(), table)
	if !ok {
		t.Fatalf("resolveCommandDispatch(%q) did not resolve", kctx.Command())
	}
	if sub != "run-local" {
		t.Fatalf("resolveCommandDispatch sub = %q, want %q", sub, "run-local")
	}
	if got, want := externalCommandArgs(d, sub), []string{"run-local", "mybed", "--run-id", "42"}; !equalStrings(got, want) {
		t.Fatalf("externalCommandArgs(d, %q) = %v, want %v", sub, got, want)
	}
	// Yet the generated `hidden:""` tag marks the node Hidden (kong build.go: tag.Hidden →
	// node.Hidden), so `--help` and the CLI model keep it invisible; the visible sibling is not.
	byName := map[string]*kong.Node{}
	for _, child := range parser.Model.Children[0].Children {
		byName[child.Name] = child
	}
	visible, ok := byName["visible"]
	if !ok || visible.Hidden {
		t.Fatalf("visible child missing or flagged hidden: %+v", byName)
	}
	hidden, ok := byName["run-local"]
	if !ok {
		t.Fatal("run-local child missing — hidden-but-reachable must still render a Kong cmd node")
	}
	if !hidden.Hidden {
		t.Fatal("run-local child not flagged Hidden — nestedSubcommandType must emit `hidden:\"\"` for a Hidden declared subcommand")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// assertCommandEnv checks commandExecEnv stripped the two D-PROTO-2 socket variables (so the
// fork/exec'd plugin runs in CLI mode, not serve mode — transport.IsServeMode) and stamped CHARLY_BIN.
func assertCommandEnv(t *testing.T, env []string, word string) {
	t.Helper()
	pluginSock := transport.PluginSocketEnv + "="
	hostSock := transport.HostSocketEnv + "="
	hasBin := false
	hasWord := false
	for _, e := range env {
		if strings.HasPrefix(e, pluginSock) || strings.HasPrefix(e, hostSock) {
			t.Fatalf("env must NOT carry a plugin transport socket variable (the plugin would enter serve mode): %q", e)
		}
		if strings.HasPrefix(e, "CHARLY_BIN=") {
			hasBin = true
		}
		if e == "CHARLY_COMMAND_WORD="+word {
			hasWord = true
		}
	}
	if !hasBin {
		t.Fatal("env must stamp CHARLY_BIN so the plugin shells back to the dispatching charly")
	}
	if !hasWord {
		t.Fatalf("env must stamp CHARLY_COMMAND_WORD=%s so a multi-command plugin selects the dispatched grammar", word)
	}
}

// --- the `charly box feature run` unreachability cutover (charly#B) ---

// fakeCommandProvider / fakeNestedCommandProvider are minimal ClassCommand Providers for the
// registry parking + parented-resolve tests. The nested one additionally answers CommandParent(),
// which is exactly what register keys its parking decision on.
type fakeCommandProvider struct {
	word string
	// invoked records that dispatchCommand actually REACHED this provider. Two providers can share
	// a word (a top-level one and a nested one parked under its parent), so "which capability did
	// the CLI run?" is only answerable by asking each of them, not by inspecting the resolve.
	invoked bool
}

func (p *fakeCommandProvider) Reserved() string     { return p.word }
func (p *fakeCommandProvider) Class() ProviderClass { return ClassCommand }
func (p *fakeCommandProvider) Invoke(context.Context, *Operation) (*Result, error) {
	p.invoked = true
	return &Result{}, nil
}

type fakeNestedCommandProvider struct {
	fakeCommandProvider
	parent string
}

func (p *fakeNestedCommandProvider) CommandParent() string { return p.parent }

// TestExportedCommandField_AlwaysExported is the regression gate for the STARTUP PANIC half of the
// cutover. exportedCommandField's contract is an EXPORTED Go field name, and reflect.StructOf
// PANICS on an unexported one — inside collectExternalCommandPlugins, which runs during main(). So
// a single declared subcommand name that broke the contract did not degrade one command, it
// aborted the whole binary before any command could run.
//
// Capitalizing the first byte only works for a leading LETTER: `__feature-box` (the hidden bridge
// leaf `charly box feature run` forwards) sanitizes to `__feature_box`, whose leading `_` ToUpper
// leaves alone. Fails without the fix — not with an assertion, but by panicking in the
// nestedSubcommandType arm below, exactly as the real binary did.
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
	}
	// The property that actually matters: reflect.StructOf must ACCEPT the derived name. This is
	// the call that panicked the binary at startup.
	subs := []climodel.CLISubcommand{{Name: "__feature-box", Help: "hidden bridge leaf", Hidden: true}}
	_ = nestedSubcommandType(subs) // panics on the pre-fix derivation
}

// TestResolveCommand_NestedWinsOverCollidingTopLevel is the regression gate for the DISPATCH half.
// The registry deliberately gives the plain key to a TOP-LEVEL command and parks a colliding NESTED
// one at "command:<word>:<parent>" (register's parking rule). dispatchCommand resolved by the plain
// word alone, so `charly box feature run` was handed the TOP-LEVEL `charly feature` capability,
// whose grammar has no `run` — the nested command was unreachable from the day it was introduced.
//
// Fails without resolveCommand: the parented lookup returns the top-level provider.
func TestResolveCommand_NestedWinsOverCollidingTopLevel(t *testing.T) {
	r := newRegistry()
	top := &fakeCommandProvider{word: "zzfeature"}
	nested := &fakeNestedCommandProvider{fakeCommandProvider: fakeCommandProvider{word: "zzfeature"}, parent: "zzbox"}
	if err := r.register(top, "test-top"); err != nil {
		t.Fatalf("register top-level: %v", err)
	}
	if err := r.register(nested, "test-nested"); err != nil {
		t.Fatalf("register nested: %v", err)
	}

	// A NESTED invocation must reach the nested capability.
	got, ok := r.resolveCommand("zzfeature", "zzbox")
	if !ok {
		t.Fatal("resolveCommand(zzfeature, zzbox) did not resolve")
	}
	if got != Provider(nested) {
		t.Fatalf("resolveCommand(zzfeature, zzbox) returned the TOP-LEVEL provider — `charly zzbox zzfeature` would run `charly zzfeature`")
	}
	// A TOP-LEVEL invocation is unchanged.
	got, ok = r.resolveCommand("zzfeature", "")
	if !ok || got != Provider(top) {
		t.Fatalf("resolveCommand(zzfeature, \"\") = %v, ok=%v — want the top-level provider", got, ok)
	}
	// A nested word that never COLLIDED was never parked: the parented key misses and the plain key
	// answers. This is every other `box <word>` (build, validate, list, …), each uniquely worded —
	// the reason only `feature` was broken.
	lone := &fakeNestedCommandProvider{fakeCommandProvider: fakeCommandProvider{word: "zzlonely"}, parent: "zzbox"}
	if err := r.register(lone, "test-lone"); err != nil {
		t.Fatalf("register lone nested: %v", err)
	}
	if got, ok := r.resolveCommand("zzlonely", "zzbox"); !ok || got != Provider(lone) {
		t.Fatalf("resolveCommand(zzlonely, zzbox) = %v, ok=%v — want the uniquely-worded nested provider via the plain key", got, ok)
	}
}

// TestConnectPluginByWordRef_ParentedIdentityResolvesNested is the gate on the ON-DEMAND CONNECT
// path's parent threading (§3 of the one-resolution refactor). `connectPluginByWordRef` ends in a
// registry resolve; before the fix it resolved `(class, word)` — the BARE word — so a connect for a
// nested identity `command:<word>:<parent>` returned the top-level same-word twin instead of the
// nested provider. The fix threads the parent into both legs (connectBakedPlugin + resolveIdentity).
//
// It drives the REAL entry point (connectPluginByWordRef) against a registry holding BOTH a
// top-level `command:zzfeature` and a nested `command:zzfeature:zzbox`. The nested identity must
// resolve the NESTED provider; the bare (parentless) identity must resolve the TOP-LEVEL one. The
// final `resolveIdentity` leg is what makes this fail on the pre-fix `resolve(class, word)`.
func TestConnectPluginByWordRef_ParentedIdentityResolvesNested(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	saved := providerRegistry
	r := newRegistry()
	defer func() { providerRegistry = saved }()

	top := &fakeCommandProvider{word: "zzfeature"}
	nested := &fakeNestedCommandProvider{fakeCommandProvider: fakeCommandProvider{word: "zzfeature"}, parent: "zzbox"}
	if err := r.register(top, "test-top"); err != nil {
		t.Fatalf("register top: %v", err)
	}
	if err := r.register(nested, "test-nested"); err != nil {
		t.Fatalf("register nested: %v", err)
	}
	providerRegistry = r

	// The nested identity connects the NESTED provider — NOT the top-level twin.
	got, ok := connectPluginByWordRef(ClassCommand, "zzfeature", "zzbox", "")
	if !ok || got != Provider(nested) {
		t.Fatalf("connectPluginByWordRef(command, zzfeature, zzbox) = %v ok=%v — want the NESTED provider (pre-fix it returned the top-level twin)", got, ok)
	}
	// The parentless identity is unchanged: it connects the TOP-LEVEL provider.
	got, ok = connectPluginByWordRef(ClassCommand, "zzfeature", "", "")
	if !ok || got != Provider(top) {
		t.Fatalf("connectPluginByWordRef(command, zzfeature, \"\") = %v ok=%v — want the top-level provider", got, ok)
	}
}

// TestCommandRunParams_RunInputConfig pins the first `run` TerminalFrame input: #RunInput carrying
// the command's args and the host env as an object under config (DESIGN §4.2).
func TestCommandRunParams_RunInputConfig(t *testing.T) {
	const word = "zzruncfg"
	field := exportedCommandField(word)
	holder := externalCommandHolder(word, field, nil)
	var cli struct{ kong.Plugins }
	cli.Plugins = kong.Plugins{holder}
	parser, err := kong.New(&cli, kong.Name("charly"))
	if err != nil {
		t.Fatalf("kong.New: %v", err)
	}
	if _, err := parser.Parse([]string{word, "nodes", "--wide"}); err != nil {
		t.Fatalf("kong.Parse: %v", err)
	}
	d := externalCommandDispatch{word: word, holder: holder, field: field}
	raw, err := commandRunParams(d, "")
	if err != nil {
		t.Fatalf("commandRunParams: %v", err)
	}
	var in spec.RunInput
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatalf("params is not #RunInput: %v (%s)", err, raw)
	}
	args, _ := in.Config["args"].([]any)
	if len(args) != 2 || args[0] != "nodes" || args[1] != "--wide" {
		t.Errorf("config.args = %v, want [nodes --wide]", in.Config["args"])
	}
	if _, ok := in.Config["host_env"].(map[string]any); !ok {
		t.Errorf("config.host_env = %T, want an object (not a JSON string)", in.Config["host_env"])
	}
}
