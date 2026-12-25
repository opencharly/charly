package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"testing/fstest"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// keyring is a secret driver that keeps what it is given.
type keyring struct {
	pb.CharlyClient
	mu   sync.Mutex
	held map[spec.Name]spec.Base64
	fail error
}

func (k *keyring) Read(_ context.Context, in *pb.ReadInput, _ ...grpc.CallOption) (*pb.ReadOutput, error) {
	var key spec.SecretKey
	if err := json.Unmarshal(in.GetRead(), &key); err != nil {
		return nil, err
	}
	if k.fail != nil {
		return nil, k.fail
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	value, ok := k.held[key.Name]
	if !ok {
		return nil, callerror.Answer(callerror.Errorf("not_found", "no secret %q", key.Name))
	}
	out, err := json.Marshal(spec.SecretValue{Value: value})
	return &pb.ReadOutput{Read: out}, err
}

func (k *keyring) Write(_ context.Context, in *pb.WriteInput, _ ...grpc.CallOption) (*pb.WriteOutput, error) {
	var w spec.SecretWrite
	if err := json.Unmarshal(in.GetWrite(), &w); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.held[w.Name] = w.Value
	return &pb.WriteOutput{Write: []byte(`{}`)}, nil
}

// selectsKeyring makes k the secret driver of the host, with a state root of its own.
func selectsKeyring(t *testing.T, k *keyring) {
	t.Helper()
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	store, plugins := hostStateStore, builtinPlugins
	t.Cleanup(func() { hostStateStore, builtinPlugins = store, plugins })
	hostStateStore = statestore.OpenDefault
	driver := builtinPlugin{Repo: "github.com/opencharly/plugin-secret-service", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		"charly.yml": {Data: []byte("keyring:\n  module: m\n  provide: {driver: {secret_service: {}}}\n")},
	}}
	builtinPlugins = append(schemaBuiltins(), driver)
	running(t, pluginKey(driver.Repo, "b0"), k, "driver:secret_service", "read", "write")
}

// secretCaller is a plugin that serves one call.
type secretCaller struct{ key, call string }

func (c secretCaller) ctx(t *testing.T) (context.Context, []byte) {
	return withHostCaller(t.Context(), c.key), []byte(`{"call_id":"` + c.call + `"}`)
}

func (c secretCaller) put(t *testing.T, name spec.Name, value string) error {
	t.Helper()
	ctx, header := c.ctx(t)
	digest, err := hostPutSecret(ctx, name, spec.Base64(base64.StdEncoding.EncodeToString([]byte(value))), header)
	if want := spec.Digest(contentDigest([]byte(value))); err == nil && digest != want {
		t.Errorf("put %s answers %s, want %s", name, digest, want)
	}
	return err
}

// makesSecretCallers records the plugins of these tests and the call each serves.
func makesSecretCallers(t *testing.T) (vm, vmNext, pod, command, unlisted, stray secretCaller) {
	t.Helper()
	serve := func(repo, rev, key, identity, method string, rows ...spec.Word) secretCaller {
		c := secretCaller{key: pluginKey(repo, rev), call: "put-" + repo + rev}
		knowCaller(t, servingPlugin{Key: c.key, Provide: []spec.Key{spec.Key(key)}, Rows: rows})
		recordCoreCall(c.call, hostCoreCall{Key: key, Method: method, Project: aProject, Identity: identity, Context: t.Context()})
		t.Cleanup(func() { forgetCoreCall(c.call) })
		return c
	}
	vm = serve("github.com/acme/plugin-vm", "v1", "kind:vm", "guest", "realize")
	vmNext = serve("github.com/acme/plugin-vm", "v2", "kind:vm", "later", "realize")
	pod = serve("github.com/acme/plugin-pod", "v1", "kind:pod", "app", "realize")
	command = serve("github.com/opencharly/plugin-secret", "v1", "subcommand:secret", "", opRun, "secret")
	unlisted = serve("github.com/acme/plugin-ask", "v1", "subcommand:ask", "", opRun)
	stray = serve("github.com/acme/plugin-stray", "v1", "kind:pod", "app", "realize")
	recordDeploymentOwners(aProject, map[string]string{"guest": vm.key, "later": vmNext.key, "app": pod.key})
	t.Cleanup(func() { recordDeploymentOwners(aProject, nil) })
	return
}

// TestAPluginStoresASecret (D-ROLE-7, D-SEC-4): for a deployment of its own a plugin stores a secret under a name
// no secret has, and replaces one it made, at a later release too. The run of a command that lists the row replaces any.
func TestAPluginStoresASecret(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{"by-hand": "aGFuZA=="}}
	selectsKeyring(t, k)
	vm, vmNext, pod, command, unlisted, stray := makesSecretCallers(t)
	for _, step := range []struct {
		by    secretCaller
		name  spec.Name
		value string
		code  codes.Code
	}{
		{vm, "guest-key", "one", codes.OK},
		{vm, "guest-key", "two", codes.OK},
		{vmNext, "guest-key", "three", codes.OK},
		{pod, "guest-key", "taken", codes.PermissionDenied},
		{vm, "by-hand", "taken", codes.PermissionDenied},
		{unlisted, "free", "x", codes.PermissionDenied},
		{stray, "free", "x", codes.PermissionDenied},
		{command, "by-hand", "new", codes.OK},
		{command, "guest-key", "keeper", codes.OK},
		{vm, "guest-key", "taken", codes.PermissionDenied},
	} {
		if err := step.by.put(t, step.name, step.value); status.Code(err) != step.code {
			t.Errorf("%s puts %s = %s: %v, want %s", step.by.key, step.name, step.value, err, step.code)
		}
	}
	for name, want := range map[spec.Name]string{"guest-key": "keeper", "by-hand": "new", "free": ""} {
		if got, _ := base64.StdEncoding.DecodeString(string(k.held[name])); string(got) != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
	k.fail = callerror.Answer(callerror.Errorf("unavailable", "the keyring is locked"))
	if err := vm.put(t, "unknown", "x"); status.Code(err) != codes.Unavailable || k.held["unknown"] != "" {
		t.Errorf("a driver that cannot tell whether a name is free: %v", err)
	}
}

// TestOnePluginGetsAFreeName: of two plugins that store a secret under one free name at once, one is refused.
func TestOnePluginGetsAFreeName(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, pod, _, _, _ := makesSecretCallers(t)
	for i := range 20 {
		name := spec.Name(fmt.Sprintf("free-%d", i))
		var both sync.WaitGroup
		results := make([]error, 2)
		for at, by := range []secretCaller{vm, pod} {
			both.Go(func() { results[at] = by.put(t, name, by.key) })
		}
		both.Wait()
		if a, b := status.Code(results[0]), status.Code(results[1]); a == b || a != codes.OK && b != codes.OK {
			t.Errorf("%s: the two get %v and %v", name, results[0], results[1])
		}
	}
}

// TestAPluginReadsTheSecretItMade (D-ROLE-7): its candy lists no secret, and another plugin reads none of its.
func TestAPluginReadsTheSecretItMade(t *testing.T) {
	selectsKeyring(t, &keyring{held: map[spec.Name]spec.Base64{"by-hand": "aGFuZA=="}})
	vm, vmNext, pod, _, _, _ := makesSecretCallers(t)
	if err := vm.put(t, "guest-key", "made"); err != nil {
		t.Fatal(err)
	}
	for _, read := range []struct {
		by   secretCaller
		name spec.Name
		code codes.Code
	}{{vm, "guest-key", codes.OK}, {vmNext, "guest-key", codes.OK}, {pod, "guest-key", codes.PermissionDenied}, {vm, "by-hand", codes.PermissionDenied}} {
		ctx, header := read.by.ctx(t)
		value, err := hostSecretRow(ctx, read.name, header)
		if status.Code(err) != read.code || err == nil && value != "bWFkZQ==" {
			t.Errorf("%s reads %s: %q, %v, want %s", read.by.key, read.name, value, err, read.code)
		}
	}
}

// TestThePutRowReachesTheSecretDriver: a request on the wire is answered with the digest of the value.
func TestThePutRowReachesTheSecretDriver(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, _, _, _, _ := makesSecretCallers(t)
	client := overSocket(t, coreHostServerFor(vm.key))
	header := []byte(`{"call_id":"` + "11111111111111111111111111111111" + `","key":"kind:vm","project":"` + aProject + `","deadline":"60s","grace":"10s"}`)
	recordCoreCall("11111111111111111111111111111111", hostCoreCall{Key: "kind:vm", Project: aProject, Identity: "guest", Context: t.Context()})
	t.Cleanup(func() { forgetCoreCall("11111111111111111111111111111111") })
	out, err := client.Put(t.Context(), &pb.PutInput{Put: []byte(`{"secret":"b25l","key":"wire"}`), HeaderJson: header})
	if err := callerror.Received(err, out.GetErrorJson()); err != nil {
		t.Fatal(err)
	}
	if want := `{"digest":"` + contentDigest([]byte("one")) + `"}`; string(out.GetPut()) != want || k.held["wire"] != "b25l" {
		t.Errorf("put answers %s, want %s; the driver holds %q", out.GetPut(), want, k.held["wire"])
	}
}
