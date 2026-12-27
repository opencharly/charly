package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

const testModule = "github.com/acme/plugin-probe"

// aNode is the request of a call about a node, and aDigest a digest.
const (
	aNode   = `{"identity":"web","body":{},"reference":{}}`
	aDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

// probePlugin is the plugin the test binary is when a test starts it as one, and the built-in one the tests
// call in this process. Its first argument says how it behaves.
type probePlugin struct {
	pb.UnimplementedCharlyServer
	mode string
}

// servePluginOfTest makes this process the plugin of a test, if a test started it as one.
func servePluginOfTest() {
	if transport.IsServeMode() {
		if os.Args[1] == "leaves" {
			fmt.Fprintln(os.Stderr, "no such luck")
			os.Exit(7)
		}
		transport.Serve(&probePlugin{mode: os.Args[1]})
		os.Exit(0)
	}
}

func (p *probePlugin) Describe(ctx context.Context, in *pb.Empty) (*pb.DescribeOutput, error) {
	if p.mode == "silent" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	desc := spec.DescribeOutput{Module: testModule}
	desc.Method.Subcommand = map[string][]spec.Word{"probe": {"run"}}
	desc.Method.Kind = map[string][]spec.Word{"probed": {"resolve"}}
	if p.mode == "boasts" {
		desc.Method.Verb = map[string][]spec.Word{"more": {"check"}}
	}
	return sdk.NewMeta(desc).Describe(ctx, in)
}

// Resolve answers with what the process has of the one that started it, and with what its host service said.
func (p *probePlugin) Resolve(ctx context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	if p.mode == "dies" {
		os.Exit(9)
	}
	dir, _ := os.Getwd()
	tty := "none"
	if f, err := os.Open("/dev/tty"); err == nil {
		tty = "open"
		_ = f.Close()
	}
	var open []string
	for fd := range 64 {
		if _, _, no := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); no == 0 && fd > 4 {
			if to, _ := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd)); strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "/sys/") { // Go reads its CPU limit from there
				open = append(open, to)
			}
		}
	}
	host := "reached"
	ctx = sdk.ContextWithCallHeader(ctx, in.GetHeaderJson())
	executor, err := sdk.ExecutorForInvoke(ctx, "web")
	if err == nil {
		_, err = executor.Get(ctx, spec.StoreKeyWire{State: &spec.StateKey{Identity: "web", Name: "binding"}})
	}
	if err != nil {
		host = status.Code(err).String()
	}
	value, err := json.Marshal(spec.ResolveOutput{Digest: aDigest, Value: spec.Opaque{
		"env": os.Environ(), "directory": dir, "terminal": tty, "files": open, "host": host, "pid": os.Getpid(),
	}})
	return &pb.ResolveOutput{Resolve: value}, err
}

func probeServing() servingPlugin {
	keys := []spec.Key{"subcommand:probe", "kind:probed"}
	return servingPlugin{Key: testModule + "@v1", Dir: "/", Module: testModule, Provide: keys, Words: keys}
}

func startProbe(ctx context.Context, mode string, ready time.Duration) (*pluginInstance, error) {
	return startProcess(ctx, probeServing(), []string{os.Args[0], mode}, ready)
}

func probed(t *testing.T, instance *pluginInstance) map[string]any {
	t.Helper()
	reply, err := callProvider(t.Context(), provider{instance, "probe", "kind:probed"}, opResolve, "web", []byte(aNode))
	if err != nil {
		t.Fatal(err)
	}
	var out spec.ResolveOutput
	if err := json.Unmarshal(reply, &out); err != nil {
		t.Fatal(err)
	}
	return out.Value
}

// TestAPluginProcessGetsTwoSocketsAndNothingElse (D-PROTO-2), and it reaches core on the second.
func TestAPluginProcessGetsTwoSocketsAndNothingElse(t *testing.T) {
	recordHostCaller(probeServing())
	kept, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = kept.Close() }()
	instance, err := startProbe(t.Context(), "serve", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.stop()
	got := probed(t, instance)
	if env := got["env"]; !reflect.DeepEqual(env, []any{"CHARLY_PLUGIN_SOCKET=3", "CHARLY_HOST_SOCKET=4"}) {
		t.Errorf("environment %v", env)
	}
	if got["directory"] != "/" || got["terminal"] != "none" || got["files"] != nil {
		t.Errorf("directory %v, terminal %v, files %v", got["directory"], got["terminal"], got["files"])
	}
	if got["host"] != codes.PermissionDenied.String() {
		t.Errorf("its host service answered %v to a request for the state of a deployment that is not its own", got["host"])
	}
}

// TestABuiltInPluginIsAnsweredAsAProcessIs (D-PROTO-3).
func TestABuiltInPluginIsAnsweredAsAProcessIs(t *testing.T) {
	p := probeServing()
	p.Dir = ""
	recordHostCaller(p)
	instance, err := startBuiltin(t.Context(), p, &probePlugin{mode: "serve"})
	if err != nil {
		t.Fatal(err)
	}
	if got := probed(t, instance)["host"]; got != codes.PermissionDenied.String() {
		t.Errorf("its host service answered %v", got)
	}
	if _, err := startBuiltin(t.Context(), p, &probePlugin{mode: "boasts"}); err == nil || !strings.Contains(err.Error(), "verb.more") {
		t.Errorf("a key its candy does not state: %v", err)
	}
}

// TestAPluginThatDoesNotStartSaysWhy: each failure is an error of its own.
func TestAPluginThatDoesNotStartSaysWhy(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	for mode, tc := range map[string]struct {
		ctx   context.Context
		ready time.Duration
		want  string
	}{
		"silent": {t.Context(), 300 * time.Millisecond, "did not become ready within 300ms"},
		"leaves": {t.Context(), time.Minute, "exit status 7"},
		"boasts": {t.Context(), time.Minute, "describe.method.verb.more"},
	} {
		t.Run(mode, func(t *testing.T) {
			instance, err := startProbe(tc.ctx, mode, tc.ready)
			if instance != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v, want %q", err, tc.want)
			}
		})
	}
	if _, err := startProbe(cancelled, "silent", time.Hour); err == nil || strings.Contains(err.Error(), "become ready") {
		t.Errorf("a cancelled start: %v", err)
	}
	if _, err := startProcess(t.Context(), probeServing(), []string{"/nowhere/plugin", "serve"}, time.Minute); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a binary that is not there: %v", err)
	}
}

// TestAPluginThatEndsDuringACallFailsThatCall as unavailable, naming the plugin (D-PROTO-4).
func TestAPluginThatEndsDuringACallFailsThatCall(t *testing.T) {
	instance, err := startProbe(t.Context(), "dies", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.stop()
	_, err = callProvider(t.Context(), provider{instance, "acme/probe@v1", "kind:probed"}, opResolve, "web", []byte(aNode))
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "acme/probe@v1") {
		t.Errorf("%v (%s)", err, status.Code(err))
	}
}

// TestAStoppedPluginIsGone: its process has ended when stop returns.
func TestAStoppedPluginIsGone(t *testing.T) {
	instance, err := startProbe(t.Context(), "serve", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pid := int(probed(t, instance)["pid"].(float64))
	instance.stop()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("process %d: %v", pid, err)
	}
}

// TestAnEndedCallLeavesNoCancelledStart: the start of a plugin ends with the last call that waits for it, and is no
// result, so the next call starts the plugin again.
func TestAnEndedCallLeavesNoCancelledStart(t *testing.T) {
	r := newRunningPlugins()
	p := servingPlugin{Key: "github.com/o/none@v1", Dir: t.TempDir()}
	t.Cleanup(func() { forgetCaller(p) })
	over, end := context.WithCancel(t.Context())
	end()
	_, _ = r.run(over, p)
	if _, err := r.run(t.Context(), p); err == nil || strings.Contains(err.Error(), "cancel") || !strings.Contains(err.Error(), "go.mod") {
		t.Errorf("%v", err)
	}
}

// TestOnlyAMethodTheKeyListsIsCalled (D-PROTO-5).
func TestOnlyAMethodTheKeyListsIsCalled(t *testing.T) {
	instance := &pluginInstance{methods: map[spec.Key][]spec.Word{"kind:probed": {"resolve"}}}
	_, err := callProvider(t.Context(), provider{instance, "p@v1", "kind:probed"}, opMigrate, "", nil)
	if err == nil || !strings.Contains(err.Error(), "migrate kind:probed of plugin p@v1: the plugin serves no such method") {
		t.Errorf("%v", err)
	}
}

// TestAKindWithoutRulesIsNotAskedToValidate (D-ROLE-1): it leaves the method out, and that is no error. A
// method every kind has stays one.
func TestAKindWithoutRulesIsNotAskedToValidate(t *testing.T) {
	p := probeServing()
	p.Key = testModule + "@without-rules"
	runs(t, p.Key, &pluginInstance{methods: map[spec.Key][]spec.Word{"kind:probed": {"migrate"}}})
	var said spec.ValidateOutput
	if err := askKind(t.Context(), p, opValidate, "probed", "web", spec.ValidateInput{}, &said); err != nil || len(said.Diagnostic) != 0 {
		t.Errorf("%+v, %v", said, err)
	}
	if err := askKind(t.Context(), p, opResolve, "probed", "web", spec.NodeInput{}, &spec.ResolveOutput{}); err == nil {
		t.Error("a missing resolve is no error")
	}
}

// TestNoPluginStartsAfterClose: a call that waits for a start when the program ends gets an error, and nothing is
// started for it again.
func TestNoPluginStartsAfterClose(t *testing.T) {
	r := newRunningPlugins()
	p := servingPlugin{Key: testModule + "@slow"}
	began, starts, ended := make(chan struct{}), 0, false
	got := make(chan error)
	go func() {
		_, err := r.instances.get(t.Context(), p.Key, func(ctx context.Context) (*pluginInstance, error) {
			starts++
			close(began)
			<-ctx.Done()
			ended = true
			return nil, ctx.Err()
		})
		got <- err
	}()
	<-began
	stopped := false
	ready := &sharedResult[*pluginInstance]{done: make(chan struct{}), value: &pluginInstance{stop: func() { stopped = true }}, end: func() {}}
	close(ready.done)
	r.instances.mu.Lock()
	r.instances.byKey["ready"] = ready
	r.instances.mu.Unlock()
	r.Close()
	if !ended || !stopped {
		t.Errorf("Close is over with the start ended: %v, the running plugin stopped: %v", ended, stopped)
	}
	if err := <-got; !errors.Is(err, errClosed) || starts != 1 {
		t.Errorf("the call that waits gets %v, after %d starts", err, starts)
	}
	if _, err := r.run(t.Context(), p); err == nil || err.Error() != "plugin "+p.Key+": charly is ending" {
		t.Errorf("a later call gets %v", err)
	}
}

// TestABuiltInPluginHasTheSameTimeToBeReady as one of its own process, whatever the call allows.
func TestABuiltInPluginHasTheSameTimeToBeReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		begin := time.Now()
		_, err := startBuiltin(t.Context(), probeServing(), &probePlugin{mode: "silent"})
		if took := time.Since(begin); err == nil || took != pluginReadyTimeout {
			t.Errorf("%v after %s", err, took)
		}
	})
}
