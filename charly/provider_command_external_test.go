package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/transport"
)

// TestExternalCommandExecPlan_PassthroughArgs: the arguments of a command, flags included, reach the program of
// its plugin as they are.
func TestExternalCommandExecPlan_PassthroughArgs(t *testing.T) {
	const word = "zzexeccmd"
	assertExternalCommandExecPlan(t, word, "/fake/plugins/"+word,
		[]string{word, "nodes", "--wide"}, []string{"nodes", "--wide"})
}

// assertExternalCommandExecPlan parses a command line with the grammar of the word, and checks the program, the
// arguments and the environment that dispatchExternalCommand would start it with.
func assertExternalCommandExecPlan(t *testing.T, word, bakedBin string, parse, wantTail []string) {
	t.Helper()
	// Set the D-PROTO-2 socket variables so the strip is non-trivial (assertCommandEnv checks
	// they are absent from the built exec env — otherwise the plugin would enter serve mode).
	t.Setenv(transport.PluginSocketEnv, "/tmp/fake-plugin.sock")
	t.Setenv(transport.HostSocketEnv, "/tmp/fake-host.sock")
	// A charly that a plugin called inherits both of these.
	t.Setenv("CHARLY_BIN", "/tmp/other-charly")
	t.Setenv("CHARLY_COMMAND_WORD", "other")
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
	}
	// reflect.StructOf takes the name.
	subs := []climodel.CLISubcommand{{Name: "__feature-box", Help: "hidden bridge leaf", Hidden: true}}
	_ = nestedSubcommandType(subs)
}
