package main

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/hostsvc"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// asking records a call core made of key to the plugin p, and gives what a request for that call carries.
func asking(t *testing.T, p servingPlugin, key, identity string) (context.Context, []byte) {
	t.Helper()
	knowCaller(t, p)
	id := t.Name() + "/" + p.Key + "/" + key
	recordCoreCall(id, hostCoreCall{Key: key, Identity: identity, Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(id) })
	return withHostCaller(context.Background(), p.Key), fmt.Appendf(nil, `{"call_id":%q}`, id)
}

// servedProject is a project of pods and vms, each kind served by a plugin of its own, on a host without a local document.
func servedProject(t *testing.T) {
	t.Helper()
	deployments(t, map[spec.Ref]string{"web": "pod@v1", "host": "vm@v1", "host.app": "pod@v1", "website": "vm@v1"})
}

// deployments makes a project that has these deployments, each with the plugin that serves its kind, the validated
// project of this process.
func deployments(t *testing.T, served map[spec.Ref]string) {
	t.Helper()
	documentHost(t, "")
	deployed(t, served)
}

// deployed makes that project on the host the test has.
func deployed(t *testing.T, served map[spec.Ref]string) {
	t.Helper()
	p := &loadedProject{named: map[spec.Ref]*linkedNode{}, refs: map[*linkedNode]spec.Ref{}, projectRegistry: &projectRegistry{Scopes: []*projectScope{{Project: &project{Key: "deployed"}}}}}
	for ref, plugin := range served {
		kind, _, _ := strings.Cut(plugin, "@")
		p.named[ref] = &linkedNode{
			documentNode: &documentNode{Kind: kind}, Plugin: servingPlugin{Key: plugin},
			Project: &project{kinds: kindTable{Kinds: map[string]kindRow{kind: {Deployment: true}}}},
		}
		p.refs[p.named[ref]] = ref // as a load names every node
	}
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
}

// TestARequestThatCoreRefuses (D-ROLE-7): one about no node of the call is not found, and one that is invalid says why.
// Which plugin asks plays no part.
func TestARequestThatCoreRefuses(t *testing.T) {
	servedProject(t)
	theProject.outcome.Load().project.named["shelf"] = &linkedNode{
		documentNode: &documentNode{Kind: "shelf"}, Plugin: servingPlugin{Key: "shelf@v1"}, Project: &project{kinds: kindTable{Kinds: map[string]kindRow{"shelf": {}}}},
	}
	theProject.outcome.Load().project.named["box"] = &linkedNode{
		documentNode: &documentNode{Kind: defaultKind}, Plugin: servingPlugin{Key: "candy@v1"}, Project: &project{},
	}
	ctx, header := asking(t, servingPlugin{Key: "asks@v1", Provide: []spec.Key{"verb:look"}, APIs: []spec.Word{"draw"}}, "verb:look", "")
	for name, c := range map[string]struct {
		row, key, request string
		code              codes.Code
		want              string
	}{
		"the resolve of a kind":              {opResolve, "kind:shelf", `{"identity":"shelf"}`, codes.OK, ""},
		"the validate of a kind":             {opValidate, "kind:shelf", `{"identity":"shelf"}`, codes.OK, ""},
		"the migrate of a kind":              {opMigrate, "kind:shelf", `{"identity":"shelf"}`, codes.OK, ""},
		"the build of a candy":               {opBuild, "kind:candy", `{"identity":"box","form":"image"}`, codes.OK, ""},
		"the build of another kind":          {opBuild, "kind:shelf", `{"identity":"shelf","form":"image"}`, codes.InvalidArgument, `"shelf" is of the kind shelf, and only a candy is built`},
		"the build of a deployment":          {opBuild, "kind:pod", `{"identity":"web","form":"image"}`, codes.InvalidArgument, `"web" is of the kind pod, and only a candy is built`},
		"a method of a driver":               {opStatus, "kind:pod", `{"identity":"web"}`, codes.OK, ""},
		"a node that is not there":           {opStatus, "kind:pod", `{"identity":"elsewhere"}`, codes.NotFound, `"elsewhere": it is no node of the call`},
		"a node of another kind":             {opStatus, "kind:vm", `{"identity":"web"}`, codes.InvalidArgument, `"web" is of the kind pod, not vm`},
		"a driver's method of no deployment": {opStatus, "kind:shelf", `{"identity":"shelf"}`, codes.InvalidArgument, `"shelf" is of the kind shelf, which is no deployment`},
		"a request of another shape":         {opStatus, "kind:pod", `{"identity":"web","body":{}}`, codes.InvalidArgument, "body: field not allowed"},
		"a row core alone calls":             {"admit", "kind:pod", `{"identity":"web"}`, codes.InvalidArgument, "admit: core alone calls it"},
		"a driver":                           {opStatus, "driver:podman", `{"identity":"web"}`, codes.InvalidArgument, "may not send status to driver:podman"},
		"a verb":                             {"check", "verb:look", `{}`, codes.InvalidArgument, "check: core alone calls it"},
		"no key":                             {opStatus, "pod", `{"identity":"web"}`, codes.InvalidArgument, "is not <role>:<word>"},
		"an api the candy does not list":     {opCall, "api:sign", `{}`, codes.InvalidArgument, "does not list api:sign"},
		"an api the candy lists":             {opCall, "api:draw", `{}`, codes.OK, ""},
		"a method of a node, of an api":      {opStatus, "api:draw", `{"identity":"web"}`, codes.InvalidArgument, "may not send status to api:draw"},
		"a row core alone calls, of an api":  {"grant", "api:draw", `{}`, codes.InvalidArgument, "grant: core alone calls it"},
		"the call of a kind":                 {opCall, "kind:pod", `{"identity":"web"}`, codes.InvalidArgument, "may not send call to kind:pod"},
	} {
		if _, err := authorizeHostRow(ctx, c.row, c.key, header, []byte(c.request)); status.Code(err) != c.code || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %s: %s", name, err, c.code, c.want)
		}
	}
}

// TestTheVenueACommandRunsIn (D-ROLE-7, D-VENUE-5): that of the deployment the request names, whichever plugin asks, or
// the one a check observes.
func TestTheVenueACommandRunsIn(t *testing.T) {
	servedProject(t)
	vm := servingPlugin{Key: "vm@v1", Provide: []spec.Key{"kind:vm"}}
	look := servingPlugin{Key: "look@v1", Provide: []spec.Key{"verb:look"}}
	draw := servingPlugin{Key: "draw@v1", Provide: []spec.Key{"api:draw"}}
	for name, c := range map[string]struct {
		caller servingPlugin
		about  string
		venue  spec.Ref
		want   spec.Ref
		code   codes.Code
	}{
		"its own deployment":              {vm, "host", "host", "host", codes.OK},
		"that of another plugin":          {vm, "host", "web", "web", codes.OK},
		"what a check observes":           {look, "web", "", "web", codes.OK},
		"another than a check observes":   {look, "web", "host", "host", codes.OK},
		"a check that observes none":      {look, "", "", "", codes.InvalidArgument},
		"a check of a node that is gone":  {look, "elsewhere", "", "", codes.NotFound},
		"a kind that names no deployment": {vm, "host", "", "", codes.InvalidArgument},
		"no node of the call":             {vm, "host", "elsewhere", "", codes.NotFound},
		"what the call of an api names":   {draw, "web", "host", "host", codes.OK},
		"an api that names no deployment": {draw, "web", "", "", codes.InvalidArgument},
	} {
		ctx, header := asking(t, c.caller, string(c.caller.Provide[0]), c.about)
		call, venue, err := venueCall(ctx, opExec, c.venue, header)
		if status.Code(err) != c.code || err == nil && (venue != c.want || call.found.ref != c.want || projectOf(call.Context) != theProject) {
			t.Errorf("%s: %q, %v; want %q, %s", name, venue, err, c.want, c.code)
		}
	}
	ctx, header := asking(t, vm, "kind:vm", "web")
	for name, ask := range map[string]struct {
		ctx    context.Context
		header []byte
	}{
		"no header":                      {ctx, nil},
		"an unknown call":                {ctx, []byte(`{"call_id":"unknown"}`)},
		"another plugin's call":          {withHostCaller(t.Context(), look.Key), header},
		"a caller core has no record of": {t.Context(), header},
	} {
		if _, _, err := venueCall(ask.ctx, opExec, "web", ask.header); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTheStateOfADeploymentIsItsKinds (D-ROLE-7): a plugin has the state of the deployments it serves and of no other,
// and no request reaches the state of a deployment it does not name.
func TestTheStateOfADeploymentIsItsKinds(t *testing.T) {
	servedProject(t)
	ctx, header := asking(t, servingPlugin{Key: "pod@v1", Provide: []spec.Key{"kind:pod"}}, "kind:pod", "web")
	for _, row := range []string{"get", "put", "commit"} {
		for identity, owned := range map[spec.Ref]bool{"web": true, "host.app": true, "host": false} {
			scope, err := hostCallScope(ctx, row, identity, header)
			if err != nil || scope.OwnsKind(identity) != owned || scope.OwnsKind("web") != (identity == "web") {
				t.Errorf("%s of the state of %s: %v, owned = %v", row, identity, err, !owned)
			}
		}
		if scope, err := hostCallScope(ctx, row, "nowhere", header); status.Code(err) != codes.NotFound {
			t.Errorf("%s of the state of no node: %v, %v", row, scope, err)
		}
	}
	if scope, err := hostCallScope(ctx, "list", "", header); err != nil || scope.RecordPlugin != "pod" || scope.OwnsKind != nil {
		t.Errorf("a request about the plugin's own records: %+v, %v", scope, err)
	}
}

// TestTheClosureIsForACallOfCore (D-PLUG-6, D-PROTO-12): core answers about the project of a call it made.
func TestTheClosureIsForACallOfCore(t *testing.T) {
	inUse(t)
	ctx, header := asking(t, servingPlugin{Key: "any@v1", Provide: []spec.Key{"subcommand:anything"}}, "subcommand:anything", "")
	if _, err := hostClosureRow(ctx, nil, header); err != nil {
		t.Error(err)
	}
	if _, err := hostClosureRow(ctx, nil, []byte(`{"call_id":"none"}`)); err == nil {
		t.Error("a request for no call of core was answered")
	}
}

// TestWhatACandyListsReachesCore (D-CAP-5): a plugin that lists an api calls it, in a call of core that is about no node
// and of no other plugin.
func TestWhatACandyListsReachesCore(t *testing.T) {
	const sign = "github.com/opencharly/plugin-sign"
	src := wordSource(t, map[string]map[string]string{sign + ":v1": {"charly.yml": "sign:\n  module: " + sign + "\n  provide: {api: {sign: {}}}\n"}})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: opencharly/plugin-own\nplugin: {sign: '@" + sign + ":v1'}\n" +
		"own: {module: m, provide: {subcommand: {own: {}}}, need: {api: {sign: {}}}}\n"})
	r, err := openProject(dir, "", nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	own, declared := r.Scopes[0].Words.Own[0], r.Reached[0]
	theProject.registered = r
	t.Cleanup(func() { theProject.registered = nil })
	api := &apiOwner{}
	runs(t, declared.Key, &pluginInstance{
		client: api, methods: map[spec.Key][]spec.Word{"api:sign": {opCall}},
		api: always(apiMessagesOf(apiPlugin(declared.Key, "sign", `#SignApi: load: {request: {}, reply: {}}`, "api:sign"), noProvider)),
	})
	ctx, header := asking(t, own, "subcommand:own", "")
	if _, err := relayHostRow(ctx, "call", "api:sign", []byte(`{"request":{"load":{}}}`), header); err != nil {
		t.Fatal(err)
	}
	if api.call.Key != "api:sign" || api.call.Identity != "" {
		t.Errorf("the api serves %+v", api.call)
	}
	ctx, header = asking(t, own, "subcommand:own", "web")
	if _, err := relayHostRow(ctx, "call", "api:sign", []byte(`{"request":{"load":{}}}`), header); err != nil || api.call.Identity != "web" {
		t.Errorf("in a call about a deployment (D-SEC-1), the api serves %+v, %v", api.call, err)
	}
}

// TestWhatAPluginMayStart (D-ROLE-7, D-ROLE-10): the methods of a node that core knows are those the contract has a request of a
// plugin for, and a plugin sends each under the key of a kind alone. Each method that core alone calls is answered
// `invalid` over the socket, whatever its key. The two calls of the service that are no methods of the contract,
// `describe` and `shutdown`, are not among them.
func TestWhatAPluginMayStart(t *testing.T) {
	servedProject(t)
	caller := servingPlugin{Key: "asks@v1", Provide: []spec.Key{"verb:look"}, APIs: []spec.Word{"draw"}}
	knowCaller(t, caller)
	id := strings.Repeat("a", 32)
	recordCoreCall(id, hostCoreCall{Key: "verb:look", Identity: "web", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(id) })
	rows := make([]string, 0, len(pb.Charly_ServiceDesc.Methods)+len(pb.Charly_ServiceDesc.Streams))
	for _, m := range pb.Charly_ServiceDesc.Methods {
		rows = append(rows, m.MethodName)
	}
	for _, m := range pb.Charly_ServiceDesc.Streams {
		rows = append(rows, m.StreamName)
	}
	others := []string{"call", "run", "describe", "shutdown", "get", "put", "list", "delete", "commit", "project", "report", "step", "closure", "exec", "forward"}
	host := reflect.ValueOf(overSocket(t, coreHostServerFor(caller.Key)))
	for _, row := range rows {
		starts := slices.Contains(kindMethods, row) || slices.Contains(driverMethods, row)
		if err := hostsvc.CheckCallerRequest(row, []byte(`{}`)); starts == strings.Contains(err.Error(), "does not exist") {
			t.Errorf("a plugin starts %s: %t, and the contract says %v", row, starts, err)
		}
		if slices.Contains(others, row) {
			continue
		}
		for _, key := range []string{"kind:pod", "driver:podman", "api:draw", "verb:look"} {
			header := fmt.Appendf(nil, `{"call_id":%q,"key":%q,"project":%q,"deadline":"60s","grace":"10s"}`, id, key, aProject)
			if starts {
				if _, err := authorizeHostRow(withHostCaller(t.Context(), caller.Key), row, key, header, []byte(`{"identity":"web"}`)); key != "kind:pod" && status.Code(err) != codes.InvalidArgument {
					t.Errorf("%s of %s: %v", row, key, err)
				}
				continue
			}
			name := strings.ToUpper(row[:1]) + row[1:]
			call := host.MethodByName(name)
			in := reflect.New(call.Type().In(1).Elem())
			in.Elem().FieldByName(name).SetBytes([]byte(`{"identity":"web"}`))
			in.Elem().FieldByName("HeaderJson").SetBytes(header)
			err, _ := call.Call([]reflect.Value{reflect.ValueOf(t.Context()), in})[1].Interface().(error)
			if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), row+": core alone calls it") {
				t.Errorf("%s of %s: %v", row, key, err)
			}
		}
	}
}
