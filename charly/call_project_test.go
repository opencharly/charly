package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// theProject is the project of the calls a test records. A test that changes it puts it back.
var theProject = &callProject{work: newCommandWork(false)}

func inTheProject(t *testing.T) context.Context { return withProject(t.Context(), theProject) }

// always are the same messages in every project.
func always(m *apiMessages) func(*callProject) *apiMessages {
	return func(*callProject) *apiMessages { return m }
}

// typedHere is the context of a command typed in this directory, whose project is not read.
func typedHere(t *testing.T) context.Context {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return withProject(t.Context(), &callProject{dir: dir, work: newCommandWork(false), unread: errors.New("the test does not read it")})
}

// at makes dir the directory of the test, and that of the command whose calls it records.
func at(t *testing.T, dir string) {
	t.Helper()
	t.Chdir(dir)
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	was := theProject.dir
	theProject.dir = here
	t.Cleanup(func() { theProject.dir = was })
}

// TestAFailedStartEndsWithItsCommand (D-PROTO-4, D-PROTO-25): a plugin that failed to start is not started again for the
// command that asked for it, and it is for the next one, whose plugin may be mended.
func TestAFailedStartEndsWithItsCommand(t *testing.T) {
	r := newRunningPlugins()
	p := servingPlugin{Key: "github.com/o/none@v1", Dir: t.TempDir()}
	t.Cleanup(func() { forgetCaller(p) })
	run := func(ctx context.Context) string {
		_, err := r.run(ctx, p)
		if err == nil {
			t.Fatal("it started")
		}
		return err.Error()
	}
	first, next := typedHere(t), typedHere(t)
	broken := run(first)
	if err := os.WriteFile(filepath.Join(p.Dir, "go.mod"), []byte("module example.com/none\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again := run(first); again != broken {
		t.Errorf("the same command got %q, and then %q", broken, again)
	}
	if later := run(next); later == broken {
		t.Errorf("a later command got what the first one did: %q", later)
	}
}

// gitHost makes `host.example.org` a directory of the test, empty until serve gives it the repository acme/plugin-y, with
// a command y whose definition says text, and v1 at its newest commit. It returns a project that declares that plugin.
func gitHost(t *testing.T) (dir string, serve func(text string)) {
	t.Helper()
	documentHost(t, "")
	hosts, from, config := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[url \"file://"+hosts+"/\"]\n\tinsteadOf = https://\n[user]\n\tname = x\n\temail = x@example.org\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // what the store shows of a repository is read-only
		_ = filepath.WalkDir(os.Getenv("CHARLY_CACHE_HOME"), func(at string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				err = os.Chmod(at, 0o700) //nolint:gosec // a directory of the test, which removes it
			}
			return err
		})
	})
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) {
		t.Helper()
		if out, err := osexec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	git("init", "-q", from)
	return writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {y: '@host.example.org/acme/plugin-y:v1'}\n"}), func(text string) {
		t.Helper()
		for name, data := range withCommands("// "+text+"\n#YSubcommand: {args!: [...string]}\n", "repo: host.example.org/acme/plugin-y\ny:\n  description: d\n  module: example.com/commands\n  provide: {subcommand: {y: {}}}\n") {
			at := filepath.Join(from, name)
			if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, []byte(data), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		git("-C", from, "add", "-A")
		git("-C", from, "commit", "-qm", text)
		git("-C", from, "tag", "-f", "v1")
		git("-C", from, "push", "-q", "-f", "--mirror", bareOf(t, hosts))
	}
}

// bareOf is the repository acme/plugin-y of the host in hosts, made if there is none.
func bareOf(t *testing.T, hosts string) string {
	t.Helper()
	at := filepath.Join(hosts, "host.example.org/acme/plugin-y.git")
	if out, err := osexec.CommandContext(t.Context(), "git", "init", "-q", "--bare", at).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	return at
}

// TestARepositoryIsAskedForAgainByTheNextCommand (D-PROTO-25): that a host did not answer one command says nothing to the
// next one.
func TestARepositoryIsAskedForAgainByTheNextCommand(t *testing.T) {
	dir, serve := gitHost(t)
	if p := projectIn(t.Context(), dir, false); p.unread == nil || !strings.Contains(p.unread.Error(), "ls-remote") {
		t.Fatalf("while the host does not answer: %v", p.unread)
	}
	serve("first")
	if p := projectIn(t.Context(), dir, false); p.unread != nil {
		t.Errorf("when it does again: %v", p.unread)
	}
}

// TestAStartedCommandIsGivenNoRefresh (D-STORE-5): the option is of the command line that has it, so a started command has
// a tag as it is kept, where the option finds it moved.
func TestAStartedCommandIsGivenNoRefresh(t *testing.T) {
	dir, serve := gitHost(t)
	was, before := readProject, refreshTags
	t.Cleanup(func() { readProject, refreshTags = was, before })
	var read *projectRegistry
	readProject = func(ctx context.Context, dir string) (*projectRegistry, error) {
		var err error
		read, err = was(ctx, dir)
		return read, err
	}
	rev := func() string {
		t.Helper()
		if read == nil || len(read.Reached) != 1 {
			t.Fatalf("read %v", read)
		}
		return read.Reached[0].Key
	}
	start := func() string {
		t.Helper()
		if err := startCommand(t.Context(), "subcommand:none", []byte(`{"config":{},"directory":"`+dir+`"}`)); err == nil || !strings.Contains(err.Error(), "none") {
			t.Fatalf("a command nobody serves: %v", err)
		}
		return rev()
	}
	serve("first")
	first := start()
	serve("second")
	refreshTags = true
	if again := start(); again != first {
		t.Errorf("the started command asked the host again: %s, and then %s", first, again)
	}
	if projectIn(t.Context(), dir, true); rev() == first {
		t.Error("the option did not find the tag moved")
	}
}

// strictKind refuses a node whose own state core does not let it have.
type strictKind struct{ askingKind }

func (k *strictKind) Validate(ctx context.Context, in *pb.ValidateInput, o ...grpc.CallOption) (*pb.ValidateOutput, error) {
	out, err := k.askingKind.Validate(ctx, in, o...)
	return out, errors.Join(err, k.state[len(k.state)-1]["mine"])
}

// TestTheLocalDocumentIsJudgedForEachCommand: a kind that judges it may ask for a node of the project (D-ROLE-7), so what
// it said in one project is no answer in another.
func TestTheLocalDocumentIsJudgedForEachCommand(t *testing.T) {
	file := documentHost(t, "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\nmine: {pod: {description: d, from: store}}\n")
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	pod := hostPlugin(t, "kind:pod")
	knowCaller(t, servingPlugin{Key: pod.Key, Provide: []spec.Key{"kind:pod"}})
	kind := &strictKind{askingKind{caller: pod.Key, about: []spec.Ref{"mine"}}}
	running(t, pod.Key, kind, "kind:pod", "validate")
	broken, outside := &callProject{work: newCommandWork(false)}, &callProject{work: newCommandWork(false)}
	broken.outcome.Store(&loadOutcome{err: errors.New("it is broken")})
	outside.outcome.Store(&loadOutcome{err: noProjectError{"/"}})
	for i, c := range []struct {
		in    *callProject
		asked int
		want  string
	}{{broken, 1, "it is broken"}, {broken, 1, "it is broken"}, {outside, 2, ""}} {
		_, err := standingDocument(withProject(t.Context(), c.in), file)
		if len(kind.state) != c.asked || c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%d: the kind was asked %d times, want %d: %v, want %q", i, len(kind.state), c.asked, err, c.want)
		}
	}
}

// TestACallProjectThatCannotBeReadSaysWhy, and charly has the commands of the built-in plugins then.
func TestACallProjectThatCannotBeReadSaysWhy(t *testing.T) {
	documentHost(t, "") // it puts the built-in plugins back
	builtinPlugins = nil
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\n"})
	gone := t.TempDir()
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	here := projectHere(t.Context())
	unset := func(t *testing.T) {
		for _, name := range []string{"CHARLY_CONFIG_HOME", "XDG_CONFIG_HOME", "HOME"} {
			t.Setenv(name, "")
		}
	}
	for want, p := range map[string]func(*testing.T) *callProject{
		"no such file":         func(*testing.T) *callProject { return here },
		"no command made this": func(t *testing.T) *callProject { return projectOf(t.Context()) },
		"HOME":                 func(t *testing.T) *callProject { unset(t); return projectIn(t.Context(), dir, false) },
		"yaml": func(t *testing.T) *callProject {
			return projectIn(t.Context(), writeTree(t, map[string]string{"charly.yml": "a: [\n"}), false)
		},
	} {
		t.Run(want, func(t *testing.T) {
			read := p(t)
			if read.unread == nil || !strings.Contains(read.unread.Error(), want) {
				t.Errorf("unread: %v", read.unread)
			}
			if _, err := read.serves("", "api:push"); !errors.Is(err, read.unread) {
				t.Errorf("an api: %v", err)
			}
			if commands, err := read.commands(); err != nil || len(commands) != 0 {
				t.Errorf("%v, %v", commands, err)
			}
			if _, err := read.work.starts.get(t.Context(), "k", func(context.Context) (*pluginInstance, error) { return nil, nil }); err != nil {
				t.Errorf("work in it: %v", err)
			}
		})
	}
	t.Run("since it was read", func(t *testing.T) {
		p := projectIn(t.Context(), dir, false)
		unset(t)
		if _, err := p.loaded(t.Context()); p.unread != nil || err == nil || !strings.Contains(err.Error(), "HOME") {
			t.Errorf("%v, %v", p.unread, err)
		}
	})
	none := t.TempDir()
	if _, err := projectIn(t.Context(), none, false).loaded(t.Context()); err == nil || !strings.Contains(err.Error(), none) {
		t.Errorf("%v, want the directory %s in it", err, none)
	}
}

// TestThePackagesAreThoseOfTheProjectOfTheCall (D-PROTO-23, D-PROTO-25), and not of the directory charly was started in.
func TestThePackagesAreThoseOfTheProjectOfTheCall(t *testing.T) {
	candy := builtInCandy(t)
	documentHost(t, "") // it puts the built-in plugins back
	builtinPlugins = []builtinPlugin{candy}
	ctx, header := asking(t, servingPlugin{Key: "demo@v1", Provide: []spec.Key{"subcommand:demo"}, Rows: []spec.Word{"plugin_package"}}, "subcommand:demo", "")
	dir := writeTree(t, files(pluginTree("own", "repo: acme/plugin-own\n"+needing("acme", "own", "{verb: {own: {}}}", "  description: d\n  package: [make]\n"), "#OwnCheck: {}\n")))
	at(t, dir)
	t.Chdir(t.TempDir())
	got, err := hostPluginPackageRow(ctx, header)
	if err != nil || !slices.Equal(got["acme/plugin-own"].Package, []spec.OsPackage{"make"}) {
		t.Errorf("%v, %v, want the packages of the plugin in %s", got, err, dir)
	}
}

// pushAPI is a built-in plugin that serves the api push, and answers with what it is given.
type pushAPI struct{ sayingAPI }

func (*pushAPI) Describe(context.Context, *pb.Empty) (*pb.DescribeOutput, error) {
	return &pb.DescribeOutput{Describe: []byte(`{"module":"github.com/opencharly/plugin-push","method":{"api":{"push":["call"]}}}`)}, nil
}

// TestTheMessagesOfAnAPIAreMadeInTheProjectOfTheCall (D-PLUG-8): it finds the plugin whose module they import.
func TestTheMessagesOfAnAPIAreMadeInTheProjectOfTheCall(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-sign:v1": files(pluginTree("sign", needing("opencharly", "sign", "{api: {sign: {}}}", ""), "#SignApi: sign: {request: {digest!: string}, reply: {}}\n")),
		"github.com/opencharly/plugin-push:v1": files(pluginTree("push", "plugin: {sign: '@github.com/opencharly/plugin-sign:v1'}\n"+needing("opencharly", "push", "{api: {push: {}}}", "  need: {api: {sign: {}}}\n"),
			"import signing \"github.com/opencharly/plugin-sign/schema\"\n\n#PushApi: push: {request: {sign!: signing.#SignApi.sign.request}, reply: {}}\n")),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {push: '@github.com/opencharly/plugin-push:v1'}\n"})
	registered, err := openProject(dir, "", nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := registered.serving("api:push")
	if err != nil {
		t.Fatal(err)
	}
	pushing := &pushAPI{sayingAPI{says: `{"reply":{"push":{}}}`}}
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before; forgetCaller(owner) })
	owner.Dir, builtinPlugins = "", []builtinPlugin{{Repo: "github.com/opencharly/plugin-push", Rev: "v1", server: pushing}}
	instance, err := startPlugin(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	served := provider{pluginInstance: instance, plugin: owner.Key, key: "api:push"}
	for want, p := range map[string]*callProject{"": {registered: registered}, "it is broken": {unread: errors.New("it is broken")}} {
		answer, err := callProviderRow(withProject(t.Context(), p), served, opCall, []byte(`{"request":{"push":{"sign":{"digest":"d"}}}}`), []byte(`{}`))
		if want == "" && (err != nil || string(answer) != pushing.says) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s, %v, want %q", answer, err, want)
		}
		first := p.messagesOf(owner)
		p.messagesOf(servingPlugin{Key: "another"})
		if again := p.messagesOf(owner); again != first {
			t.Error("they are made again for each call")
		}
	}
	if pushing.calls.Load() != 1 {
		t.Errorf("the plugin was called %d times, want once", pushing.calls.Load())
	}
}
