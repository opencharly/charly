package main

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// apiPlugin is a plugin at one rev that serves the apis its module defines.
func apiPlugin(key, name, body string, provide ...spec.Key) servingPlugin {
	return servingPlugin{Key: key, Tree: schemaPlugin(name, body).Tree, Provide: provide}
}

// noProvider is a load in which nothing provides an api.
func noProvider(string, spec.Key) (servingPlugin, error) {
	return servingPlugin{}, errors.New("nothing provides it")
}

// sayingAPI is the owner of an api that answers with what it is given, and counts the calls that reach it.
type sayingAPI struct {
	pb.UnimplementedCharlyServer
	says  string
	calls atomic.Int32
}

func (a *sayingAPI) Call(context.Context, *pb.CallInput) (*pb.CallOutput, error) {
	a.calls.Add(1)
	return &pb.CallOutput{Call: []byte(a.says)}, nil
}

// TestTheMessagesOfAnAPIAreItsOwners (D-API-1, D-PROTO-6): core holds a request and its reply to the module of the rev it
// calls. A wrong request never reaches the owner, and a wrong reply never the caller.
func TestTheMessagesOfAnAPIAreItsOwners(t *testing.T) {
	const key = spec.Key("api:image_load")
	first := apiPlugin("load@v1", "load", `#ImageLoadApi: {
	load: {request: {image!: string}, reply: {count!: int}}
	"drop-all": {request: {}, reply: {}}
}`, key)
	second := apiPlugin("load@v2", "load", `#ImageLoadApi: load: {request: {digest!: string}, reply: {count!: int}}`, key)
	const good, answer = `{"request":{"load":{"image":"web"}}}`, `{"reply":{"load":{"count":1}}}`
	for name, c := range map[string]struct {
		plugin              servingPlugin
		asked, said, reason string
		reaches             int32
	}{
		"right":                       {first, good, answer, "", 1},
		"a method with a hyphen":      {first, `{"request":{"drop-all":{}}}`, `{"reply":{"drop-all":{}}}`, "", 1},
		"right for the other rev":     {second, `{"request":{"load":{"digest":"d"}}}`, answer, "", 1},
		"the request of another rev":  {second, good, answer, "#ImageLoadApi.load.request: ", 0},
		"a wrong value":               {first, `{"request":{"load":{"image":1}}}`, answer, "#ImageLoadApi.load.request: image: it has a value", 0},
		"a field too many":            {first, `{"request":{"load":{"image":"web","tag":"a"}}}`, answer, "tag: field not allowed", 0},
		"a field too few":             {first, `{"request":{"load":{}}}`, answer, "image: field is required", 0},
		"no such method":              {first, `{"request":{"store":{}}}`, answer, `it has no method "store"`, 0},
		"two methods":                 {first, `{"request":{"load":{"image":"web"},"drop-all":{}}}`, answer, "a request has one key", 0},
		"no method":                   {first, `{"request":{}}`, answer, "a request has one key", 0},
		"no table":                    {first, `{"request":"load"}`, answer, "method.call.input: request", 0},
		"a wrong reply":               {first, good, `{"reply":{"load":{"count":"one"}}}`, "#ImageLoadApi.load.reply: count: it has a value", 1},
		"the reply of another method": {first, good, `{"reply":{"drop-all":{}}}`, `the reply is of "drop-all" and the request of "load"`, 1},
		"a reply without a method":    {first, good, `{"reply":{}}`, "a reply has one key", 1},
	} {
		owner := &sayingAPI{says: c.said}
		served := provider{&pluginInstance{
			client: overSocket(t, owner), methods: map[spec.Key][]spec.Word{key: {opCall}}, api: always(apiMessagesOf(c.plugin, noProvider)),
		}, c.plugin.Key, key}
		var calls sync.WaitGroup
		for range 4 { // several plugins call one api at once
			calls.Go(func() {
				raw, err := callProvider(t.Context(), served, opCall, "", []byte(c.asked))
				if c.reason == "" && (err != nil || string(raw) != c.said) {
					t.Errorf("%s: %s, %v", name, raw, err)
				}
				if c.reason != "" && (status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), c.reason) || raw != nil) {
					t.Errorf("%s: %s, %v; want %q", name, raw, err, c.reason)
				}
			})
		}
		calls.Wait()
		if got := owner.calls.Load(); got != 4*c.reaches {
			t.Errorf("%s: the owner got %d of 4 calls", name, got)
		}
	}
}

// TestAnAPIMayCarryTheMessagesOfAnotherItsOwnerCalls (D-MOD-1), at the rev the owner gets it at.
func TestAnAPIMayCarryTheMessagesOfAnotherItsOwnerCalls(t *testing.T) {
	inner := apiPlugin("sign@v1", "sign", `#SignApi: sign: {request: {digest!: string}, reply: {}}`, "api:sign")
	outer := apiPlugin("push@v1", "push", `import signing "github.com/opencharly/plugin-sign/schema"

#PushApi: push: {request: {sign!: signing.#SignApi.sign.request, os?: schema.#Need}, reply: {}}`, "api:acme.push")
	outer.APIs = []spec.Word{"sign", "absent"}
	provides := func(caller string, api spec.Key) (servingPlugin, error) {
		if caller == outer.Key && api == "api:sign" {
			return inner, nil
		}
		return noProvider(caller, api)
	}
	m := apiMessagesOf(outer, provides)
	if method, err := m.check("api:acme.push", apiRequest, []byte(`{"request":{"push":{"sign":{"digest":"d"}}}}`)); err != nil || method != "push" {
		t.Errorf("%q, %v", method, err)
	}
	if _, err := m.check("api:acme.push", apiRequest, []byte(`{"request":{"push":{"sign":{"digest":1}}}}`)); err == nil || !strings.Contains(err.Error(), "sign.digest") {
		t.Errorf("a wrong message of the inner api: %v", err)
	}
	_, err := apiMessagesOf(outer, noProvider).check("api:acme.push", apiRequest, []byte(`{"request":{"push":{}}}`))
	if status.Code(err) != codes.Internal || !strings.Contains(err.Error(), "the api sign: nothing provides it") {
		t.Errorf("an import nothing provides: %v", err)
	}
}

// TestAnAPIWhoseOwnerReachesAPluginAtTwoRevs (D-PLUG-8): only a module that messages import is part of them, so two
// revs of one plugin serve an api whose messages are its own.
func TestAnAPIWhoseOwnerReachesAPluginAtTwoRevs(t *testing.T) {
	const imports, use = "import signing \"github.com/opencharly/plugin-sign/schema\"\n\n", "signing.#SignApi.sign.request"
	for name, c := range map[string]struct {
		importsShip, importsPush bool
		code                     codes.Code
	}{
		"nobody imports it": {false, false, codes.OK},
		"one imports it":    {false, true, codes.OK},
		"both import it":    {true, true, codes.Internal},
	} {
		body := func(table, field, imported string, on bool) string {
			if !on {
				return table + ": {request: {" + field + "}, reply: {}}"
			}
			return imported + table + ": {request: {" + field + ", sign?: " + use + "}, reply: {}}"
		}
		ship := apiPlugin("ship@v1", "ship", "import pushing \"github.com/opencharly/plugin-push/schema\"\n"+
			body("#ShipApi: ship", "push?: pushing.#PushApi.push.request", imports, c.importsShip), "api:ship")
		push := apiPlugin("push@v1", "push", body("#PushApi: push", "os?: string", imports, c.importsPush), "api:push")
		ship.APIs, push.APIs = []spec.Word{"sign", "push"}, []spec.Word{"sign"}
		provides := func(caller string, api spec.Key) (servingPlugin, error) {
			if api == "api:push" {
				return push, nil
			}
			rev := map[string]string{"ship@v1": "sign@v1", "push@v1": "sign@v2"}[caller]
			return apiPlugin(rev, "sign", `#SignApi: sign: {request: {digest!: string}, reply: {}}`, "api:sign"), nil
		}
		_, err := apiMessagesOf(ship, provides).check("api:ship", apiRequest, []byte(`{"request":{"ship":{}}}`))
		if status.Code(err) != c.code || err != nil && !strings.Contains(err.Error(), "from two plugins, sign@v1 and sign@v2") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTheMessagesAreComposedOnce for a running plugin, however many calls it gets.
func TestTheMessagesAreComposedOnce(t *testing.T) {
	p := apiPlugin("load@v1", "load", `#LoadApi: load: {request: {}, reply: {}}`, "api:load")
	reads := &countingFS{FS: p.Tree}
	p.Tree = reads
	m := apiMessagesOf(p, noProvider)
	one := func() {
		if _, err := m.check("api:load", apiRequest, []byte(`{"request":{"load":{}}}`)); err != nil {
			t.Error(err)
		}
	}
	one()
	after := reads.opened.Load()
	for range 5 {
		one()
	}
	if got := reads.opened.Load(); after == 0 || got != after {
		t.Errorf("%d files opened by the first call, %d after six", after, got)
	}
}

type countingFS struct {
	fs.FS
	opened atomic.Int32
}

func (c *countingFS) Open(name string) (fs.File, error) {
	c.opened.Add(1)
	return c.FS.Open(name)
}

// TestAStartedPluginHasItsMessages: they are those of the plugin that runs, and of no other.
func TestAStartedPluginHasItsMessages(t *testing.T) {
	r, err := builtinsAlone(builtinPlugins)
	if err != nil {
		t.Fatal(err)
	}
	box, err := r.serving("subcommand:box")
	if err != nil {
		t.Fatal(err)
	}
	box.Provide = append(slices.Clone(box.Provide), "api:box_probe")
	running, err := startPlugin(t.Context(), box)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := running.api(theProject).check("api:box_probe", apiRequest, []byte(`{"request":{"a":{}}}`)); err == nil || !strings.Contains(err.Error(), "#BoxProbeApi") {
		t.Errorf("the module of box defines no such table: %v", err)
	}
}
