package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alecthomas/kong"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TestAPluginsOwnDeclarationServesItsCalls (D-PLUG-8): what a plugin calls runs at the rev the plugin
// declares, whatever the project declares, and an api it declares nothing for comes from the built-in copy.
func TestAPluginsOwnDeclarationServesItsCalls(t *testing.T) {
	build := "build:\n  module: example.com/build\n  provide: {subcommand: {build: {}}, api: {image: {}}}\n"
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-build:v1": {"charly.yml": build},
		"github.com/opencharly/plugin-build:v2": {"charly.yml": build},
		"github.com/acme/plugin-a:v1":           {"charly.yml": "plugin: {build: '@github.com/opencharly/plugin-build:v1'}\n" + commandDoc("a")},
		"github.com/acme/plugin-b:v1":           {"charly.yml": "plugin: {a: '@github.com/acme/plugin-a:v1'}\n" + commandDoc("b")},
		"github.com/acme/plugin-c:v1":           {"charly.yml": commandDoc("c")},
		"github.com/acme/plugin-strata:v1":      {"charly.yml": "strata:\n  module: example.com/strata\n  provide: {subcommand: {status: {}}, api: {index: {}}}\n"},
	})
	carried := builtinCommand("build")
	carried.Tree = oneDocument(build)
	dir := writeTree(t, map[string]string{"charly.yml": `plugin:
  build: '@github.com/opencharly/plugin-build:v2'
  b: '@github.com/acme/plugin-b:v1'
  c: '@github.com/acme/plugin-c:v1'
  strata: '@github.com/acme/plugin-strata:v1'
`, "own.yml": ""})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), []builtinPlugin{carried}, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		caller string
		word   spec.Key
		want   string
	}{
		"what it declares":                {"github.com/acme/plugin-a@v1", "api:image", "github.com/opencharly/plugin-build@v1"},
		"what its declaration brings in":  {"github.com/acme/plugin-b@v1", "api:image", "github.com/opencharly/plugin-build@v1"},
		"nothing declared":                {"github.com/acme/plugin-c@v1", "api:image", "github.com/opencharly/plugin-build@b0"},
		"a built-in one":                  {"github.com/opencharly/plugin-build@b0", "api:image", "github.com/opencharly/plugin-build@b0"},
		"its own api, under its own name": {"github.com/acme/plugin-strata@v1", "api:strata.index", "github.com/acme/plugin-strata@v1"},
	} {
		got, err := r.serves(c.caller, c.word)
		if err != nil || got.Key != c.want {
			t.Errorf("%s: %q, %v; want %s", name, got.Key, err, c.want)
		}
	}
	if got, err := r.serving("api:image"); err != nil || got.Key != "github.com/opencharly/plugin-build@v2" {
		t.Errorf("the project: %q, %v", got.Key, err)
	}
	if got, err := r.serves("github.com/acme/plugin-c@v1", "api:strata.index"); err == nil {
		t.Errorf("an api only another plugin's closure holds was served by %s", got.Key)
	}
	if _, err := r.serves("github.com/acme/plugin-gone@v1", "api:image"); err == nil {
		t.Error("a caller that is no plugin of the load was served")
	}
}

// recordingCommand is a plugin that serves a command and keeps the first frame of its run.
type recordingCommand struct {
	pb.UnimplementedCharlyServer
	runs  atomic.Int32
	first atomic.Pointer[pb.TerminalFrame]
}

func (p *recordingCommand) Run(stream pb.Charly_RunServer) error {
	p.runs.Add(1)
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	p.first.Store(first)
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
}

// running makes client the running instance of the plugin with this key, which serves the methods of one key,
// for the length of the test.
func running(t *testing.T, plugin string, client pb.CharlyClient, key spec.Key, methods ...spec.Word) {
	t.Helper()
	runs(t, plugin, &pluginInstance{client: client, methods: map[spec.Key][]spec.Word{key: methods}})
}

// runs makes p the running instance of the plugin with this key, for the length of the test.
func runs(t *testing.T, plugin string, p *pluginInstance) {
	t.Helper()
	started := &sharedResult[*pluginInstance]{done: make(chan struct{}), value: p, end: func() {}}
	close(started.done)
	set := func(started *sharedResult[*pluginInstance]) {
		for of, result := range map[*sharedWork[string, *pluginInstance]]*sharedResult[*pluginInstance]{&plugins.instances: started, &theProject.work.starts: nil} {
			of.mu.Lock()
			if of.byKey == nil {
				of.byKey = map[string]*sharedResult[*pluginInstance]{}
			}
			if of.byKey[plugin] = result; result == nil {
				delete(of.byKey, plugin)
			}
			of.mu.Unlock()
		}
	}
	set(started)
	t.Cleanup(func() { set(nil) })
}

// overSocket is the client of a plugin behind a real gRPC connection, as one of its own process is.
func overSocket(t *testing.T, server pb.CharlyServer) pb.CharlyClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, server)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewCharlyClient(conn)
}

// parsedCommand parses a command line with the commands of a project and returns the one it names.
func parsedCommand(t *testing.T, r *projectRegistry, line ...string) (pluginCommand, bool) {
	t.Helper()
	var cli struct{ kong.Plugins }
	grammar, commands := pluginCommands(r.commands())
	cli.Plugins = grammar
	parser, err := kong.New(&cli, kong.Name("charly"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parser.Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	return typedCommand(parsed.Command(), commands)
}

// TestACommandRunsOnThePluginThatServesIt: the word as it is typed chooses the plugin, the plugin gets its own
// name of it, and the arguments arrive as they were typed.
func TestACommandRunsOnThePluginThatServesIt(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/acme/plugin-strata:v1": withCommands("#StatusSubcommand: {args!: [...string]}\n", "strata:\n  module: example.com/strata\n  provide: {subcommand: {status: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "plugin: {strata: '@github.com/acme/plugin-strata:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	plugin := &recordingCommand{}
	running(t, "github.com/acme/plugin-strata@v1", overSocket(t, plugin), "subcommand:status", "run")
	c, ok := parsedCommand(t, r, "strata.status", "nodes", "--wide", "-h")
	if !ok {
		t.Fatal("the command is not in the grammar")
	}
	if err := dispatchCommand(typedHere(t), c, "text"); err != nil {
		t.Fatal(err)
	}
	if got := plugin.runs.Load(); got != 1 {
		t.Fatalf("the plugin ran %d times", got)
	}
	first := plugin.first.Load()
	var header spec.CallHeader
	if err := json.Unmarshal(first.GetHeaderJson(), &header); err != nil || header.Key != "subcommand:status" || header.CallID == "" {
		t.Errorf("header %s, %v", first.GetHeaderJson(), err)
	}
	var in spec.RunInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(in.Config["args"]); string(got) != `["nodes","--wide","-h"]` {
		t.Errorf("arguments %s", got)
	}
}

// TestACommandOfTwoWordsIsTypedWithAHyphen: a word is snake_case and its command is typed with hyphens (D-NAME-2,
// the command table of section 22). The plugin is called by its word, a failure names what was typed, and the
// word itself is not a second spelling.
func TestACommandOfTwoWordsIsTypedWithAHyphen(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/acme/plugin-pack:v1": withCommands("#ReleasePackageSubcommand: {args!: [...string]}\n#LocalInstallSubcommand: {args!: [...string]}\n", "pack:\n  module: example.com/pack\n  provide: {subcommand: {release_package: {}, local_install: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "plugin: {pack: '@github.com/acme/plugin-pack:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for typed, word := range map[string]string{"pack.release-package": "release_package", "pack.local-install": "local_install"} {
		plugin := &recordingCommand{}
		running(t, "github.com/acme/plugin-pack@v1", overSocket(t, plugin), spec.Key("subcommand:"+word), "run")
		c, ok := parsedCommand(t, r, typed, "deb")
		if !ok {
			t.Fatalf("%s is not in the grammar", typed)
		}
		if err := dispatchCommand(typedHere(t), c, "text"); err != nil {
			t.Fatal(err)
		}
		var header spec.CallHeader
		if err := json.Unmarshal(plugin.first.Load().GetHeaderJson(), &header); err != nil || header.Key != spec.Key("subcommand:"+word) {
			t.Errorf("%s: header %s, %v", typed, plugin.first.Load().GetHeaderJson(), err)
		}
		c.Err = errors.New("resolves to a@1 and a@2")
		if err := dispatchCommand(typedHere(t), c, "text"); err == nil || !strings.Contains(err.Error(), `command "`+typed+`" resolves`) {
			t.Errorf("a failure of %s: %v", typed, err)
		}

		var cli struct{ kong.Plugins }
		cli.Plugins, _ = pluginCommands(r.commands())
		parser, err := kong.New(&cli, kong.Name("charly"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parser.Parse([]string{"pack." + word}); err == nil {
			t.Errorf("pack.%s is accepted as a second spelling", word)
		}
	}
}

// TestEverythingAfterAWordIsItsPlugins: help and options after the word are the plugin's to answer, and those of
// charly itself stand before it.
func TestEverythingAfterAWordIsItsPlugins(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"new", "--help"}, {"--host", "x"}, {"--", "--help"}, {"-C", "x", "new"}, nil} {
		c := pluginCommand{word: "box", holder: commandHolder("box")}
		var cli struct {
			coreOptions `embed:""`
			kong.Plugins
		}
		cli.Plugins = kong.Plugins{c.holder}
		parser, err := kong.New(&cli, kong.Name("charly"), kong.Writers(io.Discard, io.Discard), kong.Exit(func(int) { t.Errorf("%q: charly answered it", args) }))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parser.Parse(append([]string{"--host", "far", "box"}, args...)); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		if got := c.args(); !slices.Equal(got, args) || cli.Host != "far" {
			t.Errorf("typed %q: the plugin gets %q, on host %q", args, got, cli.Host)
		}
	}
}

// TestACommandLearnsItsDirectoryAndProject: a plugin runs in a directory of its own, so the request says where the
// command runs and which project that is in (D-PROTO-16).
func TestACommandLearnsItsDirectoryAndProject(t *testing.T) {
	top, err := filepath.EvalSymlinks(writeTree(t, map[string]string{
		"shop/charly.yml":           "repo: example/shop\n",
		"shop/candy/web/charly.yml": "web:\n    description: a document of the project, not its root\n",
		"shop/lib/charly.yml":       "repo: example/lib\n",
		"broken/charly.yml":         "repo: [\n",
		"outside/note.txt":          "",
	}))
	if err != nil {
		t.Fatal(err)
	}
	command := commandCall{Config: spec.Opaque{"args": []string{}}, Format: "text"}
	for dir, root := range map[string]string{"shop": "shop", "shop/candy/web": "shop", "shop/lib": "shop/lib", "outside": ""} {
		raw, err := commandRunParams("where", command, filepath.Join(top, dir))
		if err != nil {
			t.Fatal(err)
		}
		want := `{"config":{"args":[]},"directory":"` + filepath.Join(top, dir) + `"`
		if root != "" {
			want += `,"repo_root":"` + filepath.Join(top, root) + `"`
		}
		if string(raw) != want+"}" {
			t.Errorf("in %s the command gets %s, want %s}", dir, raw, want)
		}
	}
	if _, err := commandRunParams("where", command, filepath.Join(top, "broken")); err == nil || !strings.Contains(err.Error(), filepath.Join("broken", "charly.yml")) {
		t.Errorf("a document that cannot be read: %v, want an error naming it", err)
	}
}

// TestACommandNoPluginServesSaysWhy: a command two revs serve stays in the grammar, and running it names both.
func TestACommandNoPluginServesSaysWhy(t *testing.T) {
	err := dispatchCommand(t.Context(), pluginCommand{word: "port", commandServing: commandServing{Err: errors.New("resolves to a@1 and a@2")}}, "text")
	if err == nil || !strings.Contains(err.Error(), `command "port" resolves to a@1 and a@2`) {
		t.Fatal(err)
	}
}

// TestEveryCommandWordMakesAnExportedField: reflect.StructOf panics on an unexported field, and main builds
// the grammar from the words of plugins.
func TestEveryCommandWordMakesAnExportedField(t *testing.T) {
	for _, word := range []string{"box", "release-package", "strata.status", "_leading", "9lives"} {
		if commandHolder(word) == nil {
			t.Error(word)
		}
	}
}
