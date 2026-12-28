package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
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
func makesSecretCallers(t *testing.T) (vm, vmNext, pod, command, unlisted, stray secretCaller) {
	t.Helper()
	serve := func(repo, rev, key, identity, method string, rows ...spec.Word) secretCaller {
		c := secretCaller{key: pluginKey(repo, rev), call: contentDigest([]byte(repo + rev))[7:39], serves: key}
		knowCaller(t, servingPlugin{Key: c.key, Provide: []spec.Key{spec.Key(key)}, Rows: rows})
		recordCoreCall(c.call, hostCoreCall{Key: key, Method: method, Identity: identity, Context: inTheProject(t)})
		t.Cleanup(func() { forgetCoreCall(c.call) })
		return c
	}
	vm = serve("github.com/acme/plugin-vm", "v1", "kind:vm", "guest", "realize")
	vmNext = serve("github.com/acme/plugin-vm", "v2", "kind:vm", "later", "realize")
	pod = serve("github.com/acme/plugin-pod", "v1", "kind:pod", "app", "realize")
	command = serve("github.com/opencharly/plugin-secret", "v1", "subcommand:secret", "", opRun, "secret")
	unlisted = serve("github.com/acme/plugin-ask", "v1", "subcommand:ask", "", opRun)
	stray = serve("github.com/acme/plugin-stray", "v1", "kind:pod", "app", "realize")
	deployed(t, map[spec.Ref]string{"guest": vm.key, "later": vmNext.key, "app": pod.key})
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

// TestAPluginStoresASecretOfALocalDeployment (D-ROLE-7, D-PLUG-5): a deployment of the local document is one of its
// plugin's too. When that document does not load, core cannot tell whose it is, and stores nothing. A command names no
// deployment, so it stores all the same.
func TestAPluginStoresASecretOfALocalDeployment(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	pod, candy := hostPlugin(t, "kind:pod"), hostPlugin(t, "kind:candy")
	for key, p := range map[spec.Key]servingPlugin{"kind:pod": pod, "kind:candy": candy, "kind:source": hostPlugin(t, "kind:source")} {
		running(t, p.Key, pickyKind{}, key, "validate")
	}
	_, _, _, command, _, _ := makesSecretCallers(t)
	about := func(p servingPlugin, key, identity string) secretCaller {
		c := secretCaller{key: p.Key, call: contentDigest([]byte(key + identity))[7:39], serves: key}
		p.Provide = []spec.Key{spec.Key(key)}
		knowCaller(t, p)
		recordCoreCall(c.call, hostCoreCall{Key: key, Method: "realize", Identity: identity, Context: inTheProject(t)})
		t.Cleanup(func() { forgetCoreCall(c.call) })
		return c
	}
	mine, notMine, box := about(pod, "kind:pod", "mine"), about(candy, "kind:candy", "mine"), about(candy, "kind:candy", "store")
	const document = "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\nmine: {pod: {description: d, from: store}}\n"
	const broken = "mine: {pod: {description: d, from: nowhere}}\n"
	file := filepath.Join(os.Getenv("CHARLY_CONFIG_HOME"), spec.UnifiedFileName)
	for _, step := range []struct {
		document string
		by       secretCaller
		name     spec.Name
		code     codes.Code
	}{
		{document, mine, "local-key", codes.OK},
		{document, mine, "local-key", codes.OK},
		{document, notMine, "free", codes.PermissionDenied},
		{document, box, "free", codes.PermissionDenied},
		{broken, mine, "local-key", codes.FailedPrecondition},
		{broken, command, "by-command", codes.OK},
	} {
		if err := os.WriteFile(file, []byte(step.document), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := step.by.put(t, step.name, step.document); status.Code(callerror.Answer(err)) != step.code {
			t.Errorf("%s puts %s: %v, want %s", step.by.call, step.name, err, step.code)
		}
	}
	if want := base64.StdEncoding.EncodeToString([]byte(document)); string(k.held["local-key"]) != want || k.held["free"] != "" {
		t.Errorf("the driver holds %v", k.held)
	}
	ctx, header := mine.ctx(t)
	if _, err := hostSecretRow(ctx, "local-key", header); status.Code(callerror.Answer(err)) != codes.FailedPrecondition {
		t.Errorf("a read while the document does not load: %v", err)
	}
}

// TestOnePluginGetsAFreeName: while core finds a name free for one plugin, no other gets it. The second plugin asks
// inside the driver's `read` for the first, between that check and the write, so it always comes at the wrong moment.
func TestOnePluginGetsAFreeName(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{}}
	selectsKeyring(t, k)
	vm, _, pod, _, _, _ := makesSecretCallers(t)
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
	if err := pod.put(t, "free", "pod"); status.Code(err) != codes.PermissionDenied || k.held["free"] != "dm0=" {
		t.Errorf("the second plugin asks again: %v; the driver holds %q", err, k.held["free"])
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

// asksFrames is a request for the api of these tests.
const asksFrames = `{"request":{"show":{}}}`

// screen is a verb that reads a secret while it serves a check, or, asked for an api, while that api serves it.
type screen struct {
	pb.CharlyClient
	t      *testing.T
	key    string
	secret spec.Name
	asks   *provider // the api it calls, which reads the secret in its place
	got    spec.Base64
	err    error
}

// serve reads the secret, or asks the api, which then does.
func (s *screen) serve(header []byte) error {
	ctx := withHostCaller(s.t.Context(), s.key)
	if s.asks == nil {
		s.got, s.err = hostSecretRow(ctx, s.secret, header)
		return nil
	}
	call, err := servedCall(ctx, "call", header)
	if err == nil {
		_, err = callServing(ctx, &call, *s.asks, opCall, "", []byte(asksFrames))
	}
	return err
}

func (s *screen) Check(_ context.Context, in *pb.CheckInput, _ ...grpc.CallOption) (*pb.CheckOutput, error) {
	return &pb.CheckOutput{Check: []byte(`{}`)}, s.serve(in.GetHeaderJson())
}

func (s *screen) Call(_ context.Context, in *pb.CallInput, _ ...grpc.CallOption) (*pb.CallOutput, error) {
	return &pb.CallOutput{Call: []byte(`{"reply":{"show":{}}}`)}, s.serve(in.GetHeaderJson())
}

// TestACheckReadsTheSecretOfItsScreen (D-ROLE-7, D-VENUE-5): a check, and an api it calls, reads the one secret that the
// display of its venue names. A call without that venue does not.
func TestACheckReadsTheSecretOfItsScreen(t *testing.T) {
	serving := func(client pb.CharlyClient, key spec.Key) provider {
		api := always(apiMessagesOf(apiPlugin("frames@v1", "frames", "#FramesApi: show: {request: {}, reply: {}}", "api:frames"), noProvider))
		return provider{pluginInstance: &pluginInstance{client: client, methods: map[spec.Key][]spec.Word{key: {opCheck, opCall}}, api: api}, key: key}
	}
	selectsKeyring(t, &keyring{held: map[spec.Name]spec.Base64{"ticket": "b25l", "outer": "b25l", "other": "b25l"}})
	deployed(t, map[spec.Ref]string{"web": pluginKey("github.com/acme/plugin-pod", "v1")})
	check := func(venue string) string { return `{"config":{"look":{}},"phase":"deployment","venue":` + venue + `}` }
	const ssh = `{"ssh":{"host":"h"},"access":`
	ticket := check(ssh + `["display"],"display":{"address":"127.0.0.1:5900","secret":"ticket"},"via":` +
		ssh + `["display"],"display":{"socket":"/run/x","secret":"outer"}}}`)
	for name, c := range map[string]struct {
		secret  spec.Name
		payload string
		code    codes.Code
	}{
		"its screen":                    {"ticket", ticket, codes.OK},
		"the screen it is entered with": {"outer", ticket, codes.PermissionDenied},
		"another secret":                {"other", ticket, codes.PermissionDenied},
		"a screen without a secret":     {"ticket", check(ssh + `["display"],"display":{"address":"127.0.0.1:5900"}}`), codes.PermissionDenied},
		"a venue without a screen":      {"ticket", check(ssh + `["exec"]}`), codes.PermissionDenied},
	} {
		for _, through := range []string{"itself", "an api"} {
			t.Run(name+" by "+through, func(t *testing.T) {
				verb := &screen{t: t, key: pluginKey("github.com/acme/plugin-look", "v1"), secret: c.secret}
				knowCaller(t, servingPlugin{Key: verb.key, Repo: "github.com/acme/plugin-look", Provide: []spec.Key{"verb:look"}})
				reads := verb
				if through == "an api" {
					reads = &screen{t: t, key: pluginKey("github.com/acme/plugin-frames", "v1"), secret: c.secret}
					knowCaller(t, servingPlugin{Key: reads.key, Repo: "github.com/acme/plugin-frames", Provide: []spec.Key{"api:frames"}})
					api := serving(reads, "api:frames")
					verb.asks = &api
				}
				if _, err := callProvider(inTheProject(t), serving(verb, "verb:look"), opCheck, "web", []byte(c.payload)); err != nil {
					t.Fatal(err)
				}
				if status.Code(reads.err) != c.code || (reads.got == "b25l") != (c.code == codes.OK) {
					t.Errorf("it reads %q, %v; want %s", reads.got, reads.err, c.code)
				}
			})
		}
	}
	frames := &screen{t: t, key: pluginKey("github.com/acme/plugin-frames", "v1"), secret: "ticket"}
	if _, err := callProvider(inTheProject(t), serving(frames, "api:frames"), opCall, "web", []byte(asksFrames)); err != nil || status.Code(frames.err) != codes.PermissionDenied {
		t.Errorf("a call for no check: %v; it reads %q, %v", err, frames.got, frames.err)
	}
	for request, want := range map[string][]spec.Name{
		`{"identity":"web","parent":{"display":{"secret":"ticket"}}}`:              {"ticket"},
		`{"venue":{"display":{"secret":"a"}},"parent":{"display":{"secret":"b"}}}`: {"a", "b"},
		`{"venue":{"display":{"secret":"a"}},"parent":7}`:                          nil,
	} {
		if got := screensOf([]byte(request)); !slices.Equal(got, want) {
			t.Errorf("the screens of %s are %q, want %q", request, got, want)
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

// TestACallerOfNoRepositoryIsRefused (D-ROLE-7, D-PROTO-14): a secret nobody made is never the own one of a plugin
// whose repository core does not know, and such a plugin has no records and no section.
func TestACallerOfNoRepositoryIsRefused(t *testing.T) {
	k := &keyring{held: map[spec.Name]spec.Base64{"by-hand": "aGFuZA=="}}
	selectsKeyring(t, k)
	_, _, _, _, _, _ = makesSecretCallers(t)
	nobody := secretCaller{key: "nobody@v1", call: "put-nobody"}
	p := servingPlugin{Key: nobody.key, Provide: []spec.Key{"kind:vm"}}
	recordHostCaller(p) // knowCaller would fill in a repository
	t.Cleanup(func() { forgetCaller(p) })
	recordCoreCall(nobody.call, hostCoreCall{Key: "kind:vm", Method: "realize", Identity: "guest", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(nobody.call) })
	deployed(t, map[spec.Ref]string{"guest": nobody.key})
	ctx, header := nobody.ctx(t)
	if err := nobody.put(t, "by-hand", "taken"); status.Code(err) != codes.PermissionDenied || k.held["by-hand"] != "aGFuZA==" {
		t.Errorf("put secret: %v; the driver holds %q", err, k.held["by-hand"])
	}
	if value, err := hostSecretRow(ctx, "by-hand", header); status.Code(err) != codes.PermissionDenied || value != "" {
		t.Errorf("get secret: %q, %v", value, err)
	}
	if section, err := hostConfigRow(ctx, header); status.Code(err) != codes.PermissionDenied {
		t.Errorf("get config: %v, %v", section, err)
	}
	if scope := hostCallScope(ctx, "get", header); scope != nil {
		t.Errorf("a scope with the records of %q", scope.RecordPlugin)
	}
}
