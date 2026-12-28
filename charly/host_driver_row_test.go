package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// readDriver is a driver of these tests, which answers a method that reads and keeps what it was asked.
type readDriver struct {
	pb.CharlyClient
	answer string
	asked  []string
	calls  []hostCoreCall
}

func (d *readDriver) keep(row string, payload, headerJSON []byte) []byte {
	d.asked = append(d.asked, row+" "+string(payload))
	d.calls = append(d.calls, callIn(headerJSON))
	return []byte(d.answer)
}

func (d *readDriver) Status(_ context.Context, in *pb.StatusInput, _ ...grpc.CallOption) (*pb.StatusOutput, error) {
	return &pb.StatusOutput{Status: d.keep("status", in.GetStatus(), in.GetHeaderJson())}, nil
}

func (d *readDriver) Venue(_ context.Context, in *pb.VenueInput, _ ...grpc.CallOption) (*pb.VenueOutput, error) {
	return &pb.VenueOutput{Venue: d.keep("venue", in.GetVenue(), in.GetHeaderJson())}, nil
}

// callIn is core's record of the call a header names.
func callIn(headerJSON []byte) hostCoreCall {
	id := strings.SplitN(string(headerJSON), `"call_id":"`, 2)
	call, _ := hostCoreCallByID(id[len(id)-1][:32])
	return call
}

// aHostWithDrivers is a host whose local document holds `driver:`, with one plugin for each of these drivers.
func aHostWithDrivers(t *testing.T, document string, words ...string) map[string]*readDriver {
	t.Helper()
	config := t.TempDir()
	t.Setenv("CHARLY_CONFIG_HOME", config)
	if err := os.WriteFile(filepath.Join(config, spec.UnifiedFileName), []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	builtinPlugins = schemaBuiltins()
	drivers := map[string]*readDriver{}
	for _, word := range words {
		p := builtinPlugin{Repo: "github.com/opencharly/plugin-" + word, Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
			"charly.yml": {Data: fmt.Appendf(nil, "p:\n  module: m\n  provide: {driver: {%s: {}}}\n", word)},
		}}
		builtinPlugins = append(builtinPlugins, p)
		drivers[word] = &readDriver{answer: `{"state":"running"}`}
		running(t, pluginKey(p.Repo, string(p.Rev)), drivers[word], spec.Key("driver:"+word), opStatus, opVenue)
	}
	return drivers
}

// aProjectToRead makes the project of these tests the one of the process, and gives what a command that may read its
// deployments sends with a request.
func aProjectToRead(t *testing.T) (context.Context, []byte) {
	t.Helper()
	p, _ := loadOf(t, `base: {description: d, from: lib.image}
web: {pod: {description: d, from: base}}
work:
  kubernetes:
    description: d
    app: {pod: {description: d, from: base}}
`, "image: {source: {url: 'https://example.com/x'}}\n")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	return asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:user"}}, "subcommand:user", "")
}

// TestTheSelectedDriverReadsADeployment (D-ROLE-7, D-DRV-1): the driver the host selects for the kind of the node
// answers, that of the cluster for a pod inside one, and it gets what core derives of the node.
func TestTheSelectedDriverReadsADeployment(t *testing.T) {
	for name, c := range map[string]struct{ document, key, node, driver string }{
		"the default":                     {"", "kind:pod", "web", "podman"},
		"the one the document selects":    {"driver: {pod: docker}\n", "kind:pod", "web", "docker"},
		"a cluster":                       {"driver: {pod: docker}\n", "kind:kubernetes", "work", "kind"},
		"a pod in a cluster":              {"driver: {pod: docker}\n", "kind:pod", "work.app", "kind"},
		"a pod in a cluster of the other": {"driver: {kubernetes: k3s}\n", "kind:pod", "work.app", "k3s"},
	} {
		t.Run(name, func(t *testing.T) {
			drivers := aHostWithDrivers(t, c.document, "podman", "docker", "kind", "k3s")
			ctx, header := aProjectToRead(t)
			out, err := relayHostRow(ctx, opStatus, c.key, fmt.Appendf(nil, `{"identity":%q}`, c.node), header)
			if err != nil || string(out) != `{"state":"running"}` {
				t.Fatalf("%s, %v", out, err)
			}
			for word, d := range drivers {
				if want := word == c.driver; want != (len(d.asked) == 1) {
					t.Errorf("the driver %s was asked %q, want only %s", word, d.asked, c.driver)
				}
			}
			d := drivers[c.driver]
			if call := d.calls[0]; call.Key != "driver:"+c.driver || call.Identity != c.node || call.Method != opStatus || call.Serves != nil {
				t.Errorf("the driver serves %+v, want a call of core about %s", call, c.node)
			}
			var asked struct {
				Body map[string]any `json:"body"`
			}
			if err := json.Unmarshal([]byte(strings.SplitN(d.asked[0], " ", 2)[1]), &asked); err != nil || asked.Body["description"] != "d" {
				t.Errorf("the driver was asked %s, want the body of the node", d.asked[0])
			}
		})
	}
}

// TestADeploymentOfTheLocalDocumentIsRead (D-ROLE-7): the driver gets it as the local document writes it.
func TestADeploymentOfTheLocalDocumentIsRead(t *testing.T) {
	drivers := aHostWithDrivers(t, "image: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: image}\nmine: {pod: {description: of this host, from: store}}\n", "podman")
	for _, key := range []spec.Key{"kind:candy", "kind:source", "kind:pod"} {
		running(t, hostPlugin(t, key).Key, pickyKind{}, key, opValidate, opResolve)
	}
	ctx, header := aProjectToRead(t)
	if _, err := relayHostRow(ctx, opStatus, "kind:pod", []byte(`{"identity":"mine"}`), header); err != nil {
		t.Fatal(err)
	}
	if asked := drivers["podman"].asked; len(asked) != 1 || !strings.Contains(asked[0], "of this host") || !strings.Contains(asked[0], `"picked":"store"`) {
		t.Errorf("the driver was asked %q", asked)
	}
}

// TestTheDriverGetsTheNodesItsNodeNames (D-ROLE-7): with their resolved values.
func TestTheDriverGetsTheNodesItsNodeNames(t *testing.T) {
	drivers := aHostWithDrivers(t, "", "podman")
	ctx, header := aProjectToRead(t)
	drivers["podman"].answer = `{"container":{"driver":"podman","name":"web"},"access":["exec"]}`
	if _, err := relayHostRow(ctx, opVenue, "kind:pod", []byte(`{"identity":"web"}`), header); err != nil {
		t.Fatal(err)
	}
	if asked := drivers["podman"].asked; len(asked) != 1 || !strings.HasPrefix(asked[0], "venue ") || !strings.Contains(asked[0], `"reference":{"base":{`) || !strings.Contains(asked[0], `"resolved":"base"`) {
		t.Errorf("the driver was asked %q", asked)
	}
}

// TestAReadingThatIsRefused: no driver is asked.
func TestAReadingThatIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		drivers           []string
		row, key, request string
		code              codes.Code
		want              string
	}{
		"no deployment":            {[]string{"podman"}, opStatus, "kind:candy", `{"identity":"base"}`, codes.FailedPrecondition, `"base" is no deployment`},
		"a body of its own":        {[]string{"podman"}, opStatus, "kind:pod", `{"identity":"web","body":{}}`, codes.InvalidArgument, "body: field not allowed"},
		"a node of no load":        {[]string{"podman"}, opStatus, "kind:pod", `{"identity":"beside"}`, codes.PermissionDenied, "has no permission"},
		"a driver nothing serves":  {nil, opStatus, "kind:pod", `{"identity":"web"}`, codes.FailedPrecondition, "the pod driver podman"},
		"under the key of an api":  {[]string{"podman"}, opStatus, "api:image", `{"identity":"web"}`, codes.PermissionDenied, "does not list"},
		"a method that changes it": {[]string{"podman"}, "realize", "kind:pod", `{"identity":"web"}`, codes.PermissionDenied, "has no permission"},
	} {
		t.Run(name, func(t *testing.T) {
			drivers := aHostWithDrivers(t, "", c.drivers...)
			ctx, header := aProjectToRead(t)
			out, err := relayHostRow(ctx, c.row, c.key, []byte(c.request), header)
			if status.Code(callerror.Answer(err)) != c.code || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s, %v; want %s: %s", out, err, c.code, c.want)
			}
			for word, d := range drivers {
				if len(d.asked) > 0 {
					t.Errorf("the driver %s was asked %q", word, d.asked)
				}
			}
		})
	}
}

// TestADriverWithoutTheMethodIsNotCalled (D-ROLE-1).
func TestADriverWithoutTheMethodIsNotCalled(t *testing.T) {
	drivers := aHostWithDrivers(t, "", "podman")
	running(t, "github.com/opencharly/plugin-podman@b0", drivers["podman"], "driver:podman", opStatus)
	ctx, header := aProjectToRead(t)
	_, err := relayHostRow(ctx, opVenue, "kind:pod", []byte(`{"identity":"web"}`), header)
	if status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), "has no such method") || len(drivers["podman"].asked) > 0 {
		t.Errorf("%v, asked %q", err, drivers["podman"].asked)
	}
}

// TestWhenNoDeploymentIsRead: while a node is resolved, which could wait for its own value; and for a call that is over.
func TestWhenNoDeploymentIsRead(t *testing.T) {
	drivers := aHostWithDrivers(t, "", "podman")
	ctx, _ := aProjectToRead(t)
	over, end := context.WithCancel(inTheProject(t))
	end()
	for id, c := range map[string]struct {
		context context.Context
		want    string
	}{
		"resolving":  {context.WithValue(inTheProject(t), resolvingKey{}, true), "being resolved"},
		"validating": {context.WithValue(inTheProject(t), validatingKey{}, []*loadedProject{{}}), "while nodes are validated"},
		"over":       {over, "canceled"},
	} {
		recordCoreCall(id, hostCoreCall{Key: "subcommand:user", Method: opRun, Context: c.context})
		t.Cleanup(func() { forgetCoreCall(id) })
		_, err := relayHostRow(ctx, opStatus, "kind:pod", []byte(`{"identity":"web"}`), fmt.Appendf(nil, `{"call_id":%q}`, id))
		if err == nil || !strings.Contains(err.Error(), c.want) || len(drivers["podman"].asked) > 0 {
			t.Errorf("%s: %v, asked %q", id, err, drivers["podman"].asked)
		}
	}
}

// TestAnAPIIsNoWayToADriver (D-ROLE-7): the permission of a method that reads a deployment is judged under the key of
// the node's kind. A request under the key of an api the caller lists does not reach the driver.
func TestAnAPIIsNoWayToADriver(t *testing.T) {
	drivers := aHostWithDrivers(t, "", "podman")
	ctx, header := aProjectToRead(t)
	theProject.registered = theProject.outcome.Load().project.projectRegistry
	t.Cleanup(func() { theProject.registered = nil })
	hostAuthMu.Lock()
	hostCallerAPIs["user@v1"] = map[string]bool{"image": true}
	hostAuthMu.Unlock()
	if out, err := relayHostRow(ctx, opStatus, "api:image", []byte(`{"identity":"web"}`), header); err == nil || len(drivers["podman"].asked) > 0 {
		t.Errorf("%s, %v, asked %q", out, err, drivers["podman"].asked)
	}
}

// stubbornKind is a kind that resolves none of its nodes.
type stubbornKind struct{ pickyKind }

func (stubbornKind) Resolve(context.Context, *pb.ResolveInput, ...grpc.CallOption) (*pb.ResolveOutput, error) {
	return nil, callerror.Errorf("unmet", "no value today")
}

// TestAReferenceWithoutAValue (D-ROLE-7): the driver is not asked without the value of a node its node names, nor when a
// node that one names has none.
func TestAReferenceWithoutAValue(t *testing.T) {
	for _, stubborn := range []spec.Key{"kind:candy", "kind:source"} {
		drivers := aHostWithDrivers(t, "image: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: image}\nmine: {pod: {description: d, from: store}}\n", "podman")
		for _, key := range []spec.Key{"kind:candy", "kind:source", "kind:pod"} {
			var kind pb.CharlyClient = pickyKind{}
			if key == stubborn {
				kind = stubbornKind{}
			}
			running(t, hostPlugin(t, key).Key, kind, key, opValidate, opResolve)
		}
		ctx, header := aProjectToRead(t)
		out, err := relayHostRow(ctx, opStatus, "kind:pod", []byte(`{"identity":"mine"}`), header)
		if status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), "no value today") || len(drivers["podman"].asked) > 0 {
			t.Errorf("without a value of %s: %s, %v, asked %q", stubborn, out, err, drivers["podman"].asked)
		}
	}
}

// TestAMethodThatChangesADeploymentIsNotRelayed (D-ROLE-7): also not for a command whose candy lists it.
func TestAMethodThatChangesADeploymentIsNotRelayed(t *testing.T) {
	drivers := aHostWithDrivers(t, "", "podman")
	aProjectToRead(t)
	ctx, header := asking(t, servingPlugin{Key: "changes@v1", Provide: []spec.Key{"subcommand:changes"}, Rows: []spec.Word{opTransition}}, "subcommand:changes", "")
	out, err := relayHostRow(ctx, opTransition, "kind:pod", []byte(`{"identity":"web","to":"stopped"}`), header)
	if status.Code(callerror.Answer(err)) != codes.Unavailable || !strings.Contains(err.Error(), "no stage of core runs it") || len(drivers["podman"].asked) > 0 {
		t.Errorf("%s, %v, asked %q", out, err, drivers["podman"].asked)
	}
}
