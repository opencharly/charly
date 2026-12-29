package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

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
	names string // what it answers to enumerate, if not its secrets
	pb.CharlyClient
	mu   sync.Mutex
	held map[spec.Name]spec.Base64
	fail error
	// looked runs in a `read` that has looked for its secret and has not answered.
	looked func()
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
	value, ok := k.held[key.Name]
	k.mu.Unlock()
	if k.looked != nil {
		k.looked()
	}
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

func (k *keyring) Enumerate(context.Context, *pb.EnumerateInput, ...grpc.CallOption) (*pb.EnumerateOutput, error) {
	if k.fail != nil {
		return nil, k.fail
	}
	if k.names != "" {
		return &pb.EnumerateOutput{Enumerate: []byte(k.names)}, nil
	}
	out, err := json.Marshal(spec.NameList{Name: slices.AppendSeq([]spec.Name{}, maps.Keys(k.held))})
	return &pb.EnumerateOutput{Enumerate: out}, err
}

func (k *keyring) Erase(_ context.Context, in *pb.EraseInput, _ ...grpc.CallOption) (*pb.EraseOutput, error) {
	var key spec.SecretKey
	if err := json.Unmarshal(in.GetErase(), &key); err != nil {
		return nil, err
	}
	if k.fail != nil {
		return nil, k.fail
	}
	if _, ok := k.held[key.Name]; !ok {
		return nil, callerror.Answer(callerror.Errorf("not_found", "no secret %q", key.Name))
	}
	delete(k.held, key.Name)
	return &pb.EraseOutput{Erase: []byte(`{}`)}, nil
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
	running(t, pluginKey(driver.Repo, "b0"), k, "driver:secret_service", "read", "write", "enumerate", "erase")
}

// secretCaller is a plugin that serves one call.
type secretCaller struct{ key, call, serves string }

func (c secretCaller) ctx(t *testing.T) (context.Context, []byte) {
	return withHostCaller(t.Context(), c.key), c.header()
}

func (c secretCaller) header() []byte {
	return []byte(`{"call_id":"` + c.call + `","key":"` + c.serves + `","project":"` + aProject + `","deadline":"60s","grace":"10s"}`)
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
func makesSecretCallers(t *testing.T) (vm, vmNext, pod, command secretCaller) {
	t.Helper()
	serve := func(repo, rev, key, identity string) secretCaller {
		c := secretCaller{key: pluginKey(repo, rev), call: contentDigest([]byte(repo + rev))[7:39], serves: key}
		knowCaller(t, servingPlugin{Key: c.key, Provide: []spec.Key{spec.Key(key)}})
		recordCoreCall(c.call, hostCoreCall{Key: key, Identity: identity, Context: inTheProject(t)})
		t.Cleanup(func() { forgetCoreCall(c.call) })
		return c
	}
	vm = serve("github.com/acme/plugin-vm", "v1", "kind:vm", "guest")
	vmNext = serve("github.com/acme/plugin-vm", "v2", "kind:vm", "later")
	pod = serve("github.com/acme/plugin-pod", "v1", "kind:pod", "app")
	command = serve("github.com/opencharly/plugin-secret", "v1", "subcommand:secret", "")
	deployed(t, map[spec.Ref]string{"guest": vm.key, "later": vmNext.key, "app": pod.key})
	return
}

// TestAPutOfASecretReplacesNone (D-SEC-4): a name that has a value is a conflict for every plugin, the one that stored it
// too, and its value stays. A `delete` makes the name free.
func TestAPutOfASecretReplacesNone(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{"by-hand": "aGFuZA=="}}
	selectsKeyring(t, k)
	vm, _, pod, command := makesSecretCallers(t)
	for _, step := range []struct {
		by    secretCaller
		name  spec.Name
		value string
		code  codes.Code
	}{
		{vm, "guest-key", "one", codes.OK},
		{vm, "guest-key", "one", codes.Aborted},
		{pod, "guest-key", "two", codes.Aborted},
		{command, "by-hand", "new", codes.Aborted},
		{command, "token", "new", codes.OK},
	} {
		if err := step.by.put(t, step.name, step.value); status.Code(err) != step.code {
			t.Errorf("%s puts %s = %s: %v, want %s", step.by.key, step.name, step.value, err, step.code)
		}
	}
	if _, err := command.row(t, "delete", `{"secret":"by-hand"}`); err != nil {
		t.Fatal(err)
	}
	if err := command.put(t, "by-hand", "replaced"); err != nil {
		t.Errorf("a name whose secret was deleted: %v", err)
	}
	for name, want := range map[spec.Name]string{"guest-key": "one", "by-hand": "replaced", "token": "new"} {
		if got, _ := base64.StdEncoding.DecodeString(string(k.held[name])); string(got) != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
	k.fail = callerror.Answer(callerror.Errorf("unavailable", "the keyring is locked"))
	if err := vm.put(t, "unknown", "x"); status.Code(err) != codes.Unavailable || k.held["unknown"] != "" {
		t.Errorf("a driver that cannot tell whether a name is free: %v", err)
	}
}

// TestOnePluginGetsAFreeName: while core finds a name free for one plugin, no other gets it. The second plugin asks
// inside the driver's `read` for the first, between that check and the write, so it always comes at the wrong moment.
func TestOnePluginGetsAFreeName(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, pod, _ := makesSecretCallers(t)
	var meanwhile error
	k.looked = func() {
		k.looked = nil
		ctx, header := pod.ctx(t)
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, meanwhile = hostPutSecret(ctx, "free", "cG9k", header)
	}
	if err := vm.put(t, "free", "vm"); err != nil {
		t.Fatal(err)
	}
	if status.Code(callerror.Answer(meanwhile)) != codes.DeadlineExceeded || !strings.Contains(meanwhile.Error(), "another charly holds it") {
		t.Errorf("the second plugin gets %v, want to wait for the lock until its request ends", meanwhile)
	}
	if err := pod.put(t, "free", "pod"); status.Code(err) != codes.Aborted || k.held["free"] != "dm0=" {
		t.Errorf("the second plugin asks again: %v; the driver holds %q", err, k.held["free"])
	}
}

// TestThePutRowReachesTheSecretDriver: a request on the wire is answered with the digest of the value.
func TestThePutRowReachesTheSecretDriver(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, _, _ := makesSecretCallers(t)
	client := overSocket(t, coreHostServerFor(vm.key))
	header := []byte(`{"call_id":"` + "11111111111111111111111111111111" + `","key":"kind:vm","project":"` + aProject + `","deadline":"60s","grace":"10s"}`)
	recordCoreCall("11111111111111111111111111111111", hostCoreCall{Key: "kind:vm", Identity: "guest", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall("11111111111111111111111111111111") })
	out, err := client.Put(t.Context(), &pb.PutInput{Put: []byte(`{"secret":"b25l","key":"wire"}`), HeaderJson: header})
	if err := callerror.Received(err, out.GetErrorJson()); err != nil {
		t.Fatal(err)
	}
	if want := `{"digest":"` + contentDigest([]byte("one")) + `"}`; string(out.GetPut()) != want || k.held["wire"] != "b25l" {
		t.Errorf("put answers %s, want %s; the driver holds %q", out.GetPut(), want, k.held["wire"])
	}
}

// TestACallerOfNoRepositoryIsRefused (D-PROTO-14, D-STORE-2): core does not know what is its own.
func TestACallerOfNoRepositoryIsRefused(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{"by-hand": "aGFuZA=="}}
	selectsKeyring(t, k)
	_, _, _, _ = makesSecretCallers(t)
	nobody := secretCaller{key: "nobody@v1", call: "put-nobody"}
	p := servingPlugin{Key: nobody.key, Provide: []spec.Key{"kind:vm"}}
	recordHostCaller(p) // knowCaller would fill in a repository
	t.Cleanup(func() { forgetCaller(p) })
	recordCoreCall(nobody.call, hostCoreCall{Key: "kind:vm", Identity: "guest", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(nobody.call) })
	deployed(t, map[spec.Ref]string{"guest": nobody.key})
	ctx, header := nobody.ctx(t)
	if err := nobody.put(t, "by-hand", "taken"); status.Code(err) != codes.InvalidArgument || k.held["by-hand"] != "aGFuZA==" {
		t.Errorf("put secret: %v; the driver holds %q", err, k.held["by-hand"])
	}
	if value, err := hostSecretRow(ctx, "by-hand", header); status.Code(err) != codes.InvalidArgument || value != "" {
		t.Errorf("get secret: %q, %v", value, err)
	}
	if section, err := hostConfigRow(ctx, header); status.Code(err) != codes.InvalidArgument {
		t.Errorf("get config: %v, %v", section, err)
	}
	if scope, err := hostCallScope(ctx, "get", "", header); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a scope: %+v, %v", scope, err)
	}
}
