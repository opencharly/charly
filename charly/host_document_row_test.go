package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/charly/charly/internal/repository/repositorytest"
	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// askingIn is the host service of a plugin behind a real gRPC connection, as one in a process of its own reaches it, in
// a project of these files, and a context with the call core made to it.
func askingIn(t *testing.T, files map[string]string) (*sdk.Executor, context.Context) {
	t.Helper()
	at(t, writeTree(t, files))
	before := builtinPlugins
	builtinPlugins = schemaBuiltins()
	t.Cleanup(func() { builtinPlugins = before })
	asker := servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}, Rows: []spec.Word{"node", "plugin_package"}}
	knowCaller(t, asker)
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: inTheProject(t)})
	recordCoreCall(otherCall, hostCoreCall{Key: "subcommand:other", Method: opRun, Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(askerCall); forgetCoreCall(otherCall) })
	return sdk.NewInProcExecutor(overSocket(t, coreHostServerFor(asker.Key)), ""), calledAs(askerCall)
}

func calledAs(call string) context.Context {
	return exec.ContextWithCallHeader(context.Background(), exec.CallHeader{
		CallID: call, Key: "subcommand:asker", Project: "sha256:" + strings.Repeat("0", 64), Deadline: "60s", Grace: "10s"})
}

// The calls of the tests: one core made to the asker, one it made to another plugin, and one it never made.
var askerCall, otherCall, madeUpCall = strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)

var documentKey = spec.StoreKeyWire{Document: &struct{}{}}

// TestACommandReadsTheDocumentsAsTheyStand (D-PROTO-17): from any directory of the project, and again after it wrote
// one; only in a call core made to it, and only inside a project.
func TestACommandReadsTheDocumentsAsTheyStand(t *testing.T) {
	host, ctx := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\nimport: 7\nweb: {description: d, from: nothing}\n", "sub/charly.yml": "b: {description: d}\n"})
	at(t, "sub")
	for _, want := range []string{"charly.yml\n  3:1 web \n", "charly.yml\n  4:1 web \n"} {
		value, err := host.Get(ctx, documentKey)
		if err != nil || value.Document == nil {
			t.Fatalf("%+v, %v", value, err)
		}
		if got := reported(t, *value.Document); got != want {
			t.Errorf("the documents:\n%s\nwant:\n%s", got, want)
		}
		if err := os.WriteFile("../charly.yml", []byte("# moved\nrepo: acme/shop\n\nweb: {description: d}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, call := range []string{otherCall, madeUpCall} {
		if _, err := host.Get(calledAs(call), documentKey); status.Code(err) != codes.PermissionDenied {
			t.Errorf("the call %s: %v", call, err)
		}
	}
	none := t.TempDir()
	at(t, none)
	if _, err := host.Get(ctx, documentKey); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), none) {
		t.Errorf("outside a project: %v", err)
	}
}

// TestACommandLearnsTheNewestReleaseFromItsHost (D-PROTO-18): of a repository a document names that is not refused,
// asked for each time, and never the working tree that stands in for it.
func TestACommandLearnsTheNewestReleaseFromItsHost(t *testing.T) {
	host, ctx := askingIn(t, map[string]string{
		"charly.yml":     "repo: acme/shop\ndiscover: [box]\nplugin: {tool: '@github.com/acme/plugin-tool:v2026.300.0100', none: '@git.example.org/acme/plugin-none:v1', gone: '@github.com/acme/plugin-gone:v1'}\nwork: {description: d, step: [{harness_run: r, harness: a, checkout: [nonsense, github.com/acme/shop]}]}\n",
		"box/charly.yml": "bad: [\n# '@github.com/acme/refused:v1'\n",
	})
	t.Setenv("CHARLY_REPO_OVERRIDE", "acme/plugin-tool="+writeTree(t, map[string]string{"charly.yml": commandDoc("tool")})+
		",git.example.org/acme/plugin-none="+t.TempDir()+",acme/plugin-gone="+t.TempDir())
	var mu sync.Mutex
	var asked []string
	before := newestRelease
	t.Cleanup(func() { newestRelease = before })
	newestRelease = func(_ context.Context, repo string) (string, error) {
		mu.Lock()
		asked = append(asked, repo)
		mu.Unlock()
		switch repo {
		case "github.com/acme/plugin-tool":
			return "v2026.350.0001", nil
		case "git.example.org/acme/plugin-none":
			return "", repository.ErrNoRelease
		}
		return "", errors.New("the host does not answer")
	}
	var together sync.WaitGroup
	for range 2 {
		together.Go(func() {
			if value, err := host.Get(ctx, spec.StoreKeyWire{Release: "acme/plugin-tool"}); err != nil || value.Release != "v2026.350.0001" {
				t.Errorf("%+v, %v", value, err)
			}
		})
	}
	for repo, want := range map[spec.Repo]codes.Code{
		"git.example.org/acme/plugin-none": codes.NotFound, "acme/plugin-gone": codes.Unavailable, "acme/shop": codes.Unavailable,
		"acme/refused": codes.PermissionDenied, "acme/unnamed": codes.PermissionDenied,
		"nonsense": codes.InvalidArgument, "github.com/acme/shop": codes.InvalidArgument,
	} {
		together.Go(func() {
			if _, err := host.Get(ctx, spec.StoreKeyWire{Release: repo}); status.Code(err) != want {
				t.Errorf("%s: %v; want %s", repo, err, want)
			}
		})
	}
	together.Wait()
	if len(asked) != 5 {
		t.Errorf("the hosts were asked %q", asked)
	}
	if _, err := host.Get(calledAs(madeUpCall), spec.StoreKeyWire{Release: "acme/plugin-tool"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a call core did not make: %v", err)
	}
	// An import that was missing when the project was read may be there at the next request, and no document changed.
	if err := os.WriteFile("charly.yml", []byte("repo: acme/shop\nimport: {near: {path: near}}\nplugin: {tool: '@github.com/acme/plugin-tool:v1'}\napp: {pod: {description: d, from: web}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Get(ctx, spec.StoreKeyWire{Release: "acme/plugin-tool"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a repository only a refused document names: %v", err)
	}
	if err := errors.Join(os.Mkdir("near", 0o700), os.WriteFile("near/charly.yml", []byte("repo: acme/near\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Get(ctx, spec.StoreKeyWire{Release: "acme/plugin-tool"}); err != nil {
		t.Errorf("after its import came: %v", err)
	}
	// What a document names now counts, not what it named at the last request.
	if err := os.WriteFile(filepath.Join(".", "charly.yml"), []byte("repo: acme/shop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Get(ctx, spec.StoreKeyWire{Release: "acme/plugin-tool"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a repository no document names any more: %v", err)
	}
}

// TestARequestThatEndedSaysSo (D-PROTO-8): and does not blame the host of the repository for it.
func TestARequestThatEndedSaysSo(t *testing.T) {
	_, asking := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n"})
	server := coreHostServerFor("plugin-asker")
	made, _ := exec.CallHeaderFromContext(asking)
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	before := newestRelease
	t.Cleanup(func() { newestRelease = before })
	newestRelease = func(ctx context.Context, _ string) (string, error) {
		<-ctx.Done()
		return "", errors.New("git was killed")
	}
	for want, end := range map[codes.Code]func(context.Context) (context.Context, context.CancelFunc){
		codes.Canceled: func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			time.AfterFunc(time.Second, cancel)
			return ctx, cancel
		},
		codes.DeadlineExceeded: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Second)
		},
	} {
		ctx, over := end(t.Context())
		_, err := server.Get(ctx, &pb.GetInput{Get: []byte(`{"release":"acme/shop"}`), HeaderJson: header})
		over()
		if status.Code(err) != want {
			t.Errorf("the answer is %v, want %s", err, want)
		}
	}
}

// TestARequestEndsWithTheCallItIsMadeFor (D-PROTO-8): a request has no more time than what is left of its call.
func TestARequestEndsWithTheCallItIsMadeFor(t *testing.T) {
	_, asking := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {tool: '@silent.example.org/acme/plugin-tool:v1'}\n"})
	knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}, Rows: []spec.Word{"node", "plugin_package"}})
	made, _ := exec.CallHeaderFromContext(asking)
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "charly")
	t.Setenv("CHARLY_CONFIG_HOME", local)
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "charly.yml"), []byte("plugin: {tool: '@silent.example.org/acme/plugin-tool:v1'}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`{"document":{}}`, `{"release":"acme/shop"}`, `{"config":{}}`, `{"plugin_package":{}}`} {
		t.Run(key, func(t *testing.T) {
			call, over := context.WithCancel(inTheProject(t))
			defer over()
			repositorytest.EndlessHost(t, over)
			recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: call})
			if _, err := coreHostServerFor("plugin-asker").Get(t.Context(), &pb.GetInput{Get: []byte(key), HeaderJson: header}); status.Code(err) != codes.Canceled {
				t.Errorf("%v, want the end of the call", err)
			}
		})
	}
}

// TestAFetchEndsWithTheRequestItIsFor (D-PROTO-8): that of a plugin and that of an import.
func TestAFetchEndsWithTheRequestItIsFor(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	for _, names := range []string{"plugin: {tool: '@silent.example.org/acme/plugin-tool:v1'}", "import: {lib: '@silent.example.org/acme/lib:v1'}"} {
		_, asking := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n" + names + "\n"})
		knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}, Rows: []spec.Word{"node", "plugin_package"}})
		made, _ := exec.CallHeaderFromContext(asking)
		header, err := json.Marshal(made)
		if err != nil {
			t.Fatal(err)
		}
		for _, store := range []string{"document", "plugin_package"} {
			t.Run(store+" "+names, func(t *testing.T) {
				ctx, over := context.WithCancel(inTheProject(t))
				defer over()
				repositorytest.EndlessHost(t, over)
				if _, err := coreHostServerFor("plugin-asker").Get(ctx, &pb.GetInput{Get: []byte(`{"` + store + `":{}}`), HeaderJson: header}); status.Code(err) != codes.Canceled {
					t.Errorf("%v, want the end of the request", err)
				}
			})
		}
	}
}
