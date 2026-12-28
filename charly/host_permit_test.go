package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// asking records a call core made of key to the plugin p, and gives what a request for that call carries.
func asking(t *testing.T, p servingPlugin, key, identity string) (context.Context, []byte) {
	t.Helper()
	knowCaller(t, p)
	id := t.Name() + "/" + p.Key + "/" + key
	recordCoreCall(id, hostCoreCall{Key: key, Method: opRun, Identity: identity, Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(id) })
	return withHostCaller(context.Background(), p.Key), fmt.Appendf(nil, `{"call_id":%q}`, id)
}

// permitProject is a project of pods and vms, each kind served by a plugin of its own, on a host without a local document.
func permitProject(t *testing.T) {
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
	p := &loadedProject{named: map[spec.Ref]*linkedNode{}, projectRegistry: &projectRegistry{Scopes: []*projectScope{{Project: &project{Key: "deployed"}}}}}
	for ref, plugin := range served {
		kind, _, _ := strings.Cut(plugin, "@")
		p.named[ref] = &linkedNode{
			documentNode: &documentNode{Kind: kind}, Plugin: servingPlugin{Key: plugin},
			Project: &project{kinds: kindTable{Kinds: map[string]kindRow{kind: {Deployment: true}}}},
		}
	}
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
}

// TestARowIsPermittedByItsOwnWords (D-ROLE-7): each permission lets in the requests DESIGN gives it, and a row
// without one lets in none.
func TestARowIsPermittedByItsOwnWords(t *testing.T) {
	permitProject(t)
	lists := servingPlugin{Key: "lists@v1", Provide: []spec.Key{"subcommand:run", "verb:look"}, Rows: []spec.Word{"build", "step"}}
	silent := servingPlugin{Key: "silent@v1", Provide: []spec.Key{"subcommand:run"}}
	pod := servingPlugin{Key: "pod@v1", Provide: []spec.Key{"kind:pod"}}
	for _, c := range []struct {
		name      string
		caller    servingPlugin
		key, row  string
		identity  spec.Ref
		permitted bool
	}{
		{"every call may report", silent, "subcommand:run", "report", "", true},
		{"a node of the project is resolved", silent, "subcommand:run", "resolve", "web", true},
		{"a node of no project is not", silent, "subcommand:run", "resolve", "elsewhere", false},
		{"a request that names no node is not", silent, "subcommand:run", "resolve", "", false},
		{"a kind commits for its own deployment", pod, "kind:pod", "commit", "web", true},
		{"and for no other", pod, "kind:pod", "commit", "host", false},
		{"a command starts a build it lists", lists, "subcommand:run", "build", "web", true},
		{"and none it does not list", silent, "subcommand:run", "build", "web", false},
		{"a check starts no build, though its candy lists it", lists, "verb:look", "build", "web", false},
		{"nobody binds", lists, "subcommand:run", "bind", "web", false},
	} {
		ctx, header := asking(t, c.caller, c.key, "")
		call, err := servedCall(ctx, c.row, header)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if err := call.permit(c.row, spec.MethodPermits[c.row], c.identity); (err == nil) != c.permitted {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// TestWhoRunsInAVenue (D-ROLE-7, D-VENUE-5): the kind of a deployment runs in its venue and in the one it is
// written in, a check in the venue it observes, and a command in any when its candy lists the row.
func TestWhoRunsInAVenue(t *testing.T) {
	permitProject(t)
	pod := servingPlugin{Key: "pod@v1", Provide: []spec.Key{"kind:pod"}}
	vm := servingPlugin{Key: "vm@v1", Provide: []spec.Key{"kind:vm"}}
	look := servingPlugin{Key: "look@v1", Provide: []spec.Key{"verb:look"}}
	shell := servingPlugin{Key: "shell@v1", Provide: []spec.Key{"subcommand:shell"}, Rows: []spec.Word{"exec"}}
	other := servingPlugin{Key: "other@v1", Provide: []spec.Key{"subcommand:shell"}}
	for _, c := range []struct {
		name      string
		caller    servingPlugin
		key       string
		about     string
		venue     spec.Ref
		permitted bool
	}{
		{"its own deployment", pod, "kind:pod", "web", "web", true},
		{"the vm its deployment is in", pod, "kind:pod", "host.app", "host", true},
		{"the vm's kind has no way into the pod", vm, "kind:vm", "host", "host.app", false},
		{"a venue whose name only begins like its deployment's", vm, "kind:vm", "website", "web", false},
		{"what a check observes", look, "verb:look", "web", "web", true},
		{"a kind's call about a deployment that is not its own", vm, "kind:vm", "web", "web", false},
		{"what a check does not observe", look, "verb:look", "web", "host", false},
		{"a check that names no venue", look, "verb:look", "web", "", true},
		{"a check that observes none", look, "verb:look", "", "", false},
		{"a kind that names no venue", pod, "kind:pod", "web", "", false},
		{"a command that lists exec", shell, "subcommand:shell", "", "host", true},
		{"a command that lists exec, in no node of the call", shell, "subcommand:shell", "", "elsewhere", false},
		{"a command that lists exec and names no venue", shell, "subcommand:shell", "", "", false},
		{"a command that does not", other, "subcommand:shell", "", "host", false},
	} {
		ctx, header := asking(t, c.caller, c.key, c.about)
		call, venue, err := permittedVenue(ctx, c.venue, header)
		if (err == nil) != c.permitted || c.permitted && projectOf(call.Context) != theProject {
			t.Errorf("%s: %v", c.name, err)
		}
		if want := cmp.Or(c.venue, spec.Ref(c.about)); c.permitted && venue != want {
			t.Errorf("%s: it runs in the venue %q, want %q", c.name, venue, want)
		}
	}
	ctx, header := asking(t, pod, "kind:pod", "web")
	for name, ask := range map[string]struct {
		ctx    context.Context
		header []byte
	}{
		"no header":                      {ctx, nil},
		"an unknown call":                {ctx, []byte(`{"call_id":"unknown"}`)},
		"another plugin's call":          {withHostCaller(t.Context(), vm.Key), header},
		"a caller core has no record of": {t.Context(), header},
	} {
		if _, _, err := permittedVenue(ask.ctx, "web", ask.header); err == nil {
			t.Errorf("%s: a command ran in the venue", name)
		}
	}
}

// TestTheStateOfADeploymentIsItsKinds (D-ROLE-7): a plugin has the state of the deployments it serves and of no other.
func TestTheStateOfADeploymentIsItsKinds(t *testing.T) {
	permitProject(t)
	ctx, header := asking(t, servingPlugin{Key: "pod@v1", Provide: []spec.Key{"kind:pod"}}, "kind:pod", "web")
	for _, row := range []string{"get", "put", "commit"} {
		scope := hostCallScope(ctx, row, header)
		for identity, owned := range map[spec.Ref]bool{"web": true, "host.app": true, "host": false, "nowhere": false} {
			if scope.OwnsKind(identity) != owned {
				t.Errorf("%s of the state of %s: owned = %v", row, identity, !owned)
			}
		}
	}
	commit := spec.MethodPermits["commit"]
	t.Cleanup(func() { spec.MethodPermits["commit"] = commit })
	spec.MethodPermits["commit"] = nil
	if hostCallScope(ctx, "commit", header).OwnsKind("web") || !hostCallScope(ctx, "put", header).OwnsKind("web") {
		t.Error("the permission of commit is not that of its own row")
	}
}

// TestOnlyTheRunOfACommandStartsARow (D-ROLE-7): another method of the same command, such as its help, does not.
func TestOnlyTheRunOfACommandStartsARow(t *testing.T) {
	call := hostCoreCall{Key: "subcommand:run", Method: opRun, Context: inTheProject(t), Caller: "lists@v1"}
	knowCaller(t, servingPlugin{Key: "lists@v1", Provide: []spec.Key{"subcommand:run"}, Rows: []spec.Word{"build"}})
	if err := call.permit("build", spec.MethodPermits["build"], "web"); err != nil {
		t.Errorf("the run of the command: %v", err)
	}
	call.Method = "describe"
	if err := call.permit("build", spec.MethodPermits["build"], "web"); err == nil {
		t.Error("another method of the command started a build")
	}
}

// TestTheCallOfAnAPIHasThePermissionOfTheCallItServes (D-ROLE-7): what the api's own plugin lists or serves plays
// no part, and what the plugin that called it may do is what the api may do for it.
func TestTheCallOfAnAPIHasThePermissionOfTheCallItServes(t *testing.T) {
	permitProject(t)
	knowCaller(t, servingPlugin{Key: "pod@v1", Provide: []spec.Key{"kind:pod"}})
	knowCaller(t, servingPlugin{Key: "vm@v1", Provide: []spec.Key{"kind:vm", "api:sign"}, Rows: []spec.Word{"build"}})
	served := hostCoreCall{Key: "kind:pod", Context: inTheProject(t), Caller: "pod@v1"}
	api := hostCoreCall{Key: "api:sign", Context: inTheProject(t), Caller: "vm@v1", Serves: &served}
	for identity, permitted := range map[spec.Ref]bool{"web": true, "host": false} {
		if err := api.permit("commit", spec.MethodPermits["commit"], identity); (err == nil) != permitted {
			t.Errorf("commit for %s: %v", identity, err)
		}
		api.found = &foundNode{}
		if err := api.permitVenue(opExec, identity); err != nil || api.found.ref != identity {
			t.Errorf("exec in %s, where the caller has a deployment: %v, about the node %q", identity, err, api.found.ref)
		}
	}
	if err := api.permit("build", spec.MethodPermits["build"], "web"); err == nil {
		t.Error("the api started a build its caller may not start")
	}
}

// TestACommandThatListsNothingGetsOnlyWhatEveryCallMay (D-ROLE-7, D-PLUG-9): a command released before its candy
// could list a row still has the ones that permit every call, and no other.
func TestACommandThatListsNothingGetsOnlyWhatEveryCallMay(t *testing.T) {
	permitProject(t)
	knowCaller(t, servingPlugin{Key: "none@v1", Provide: []spec.Key{"subcommand:none"}})
	call := hostCoreCall{Key: "subcommand:none", Method: opRun, Context: inTheProject(t), Caller: "none@v1"}
	for _, table := range []map[string][]string{spec.MethodPermits, spec.StorePermits} {
		for row, permissions := range table {
			if err := call.permit(row, permissions, ""); (err == nil) != slices.Contains(permissions, "always") {
				t.Errorf("%s, which permits %v: %v", row, permissions, err)
			}
		}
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

// TestWhatACandyListsReachesCore (D-ROLE-7): core knows the rows that a candy lists under `host` of need and use,
// of a declared plugin and of the project's own. A plugin that lists an api calls it, and core records which call
// the new one serves.
func TestWhatACandyListsReachesCore(t *testing.T) {
	const sign = "github.com/opencharly/plugin-sign"
	src := wordSource(t, map[string]map[string]string{sign + ":v1": {"charly.yml": "sign:\n  module: " + sign + "\n  provide: {api: {sign: {}}}\n  need: {host: {closure: {}}}\n  use: {host: {audit: {}}}\n"}})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: opencharly/plugin-own\nplugin: {sign: '@" + sign + ":v1'}\n" +
		"own: {module: m, provide: {subcommand: {own: {}}}, need: {host: {step: {}}, api: {sign: {}}}, use: {host: {lease: {}}}}\n"})
	r, err := openProject(dir, "", nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	own, declared := r.Scopes[0].Words.Own[0], r.Reached[0]
	if got := fmt.Sprint(own.Rows, declared.Rows); got != "[step lease] [closure audit]" {
		t.Errorf("rows = %s", got)
	}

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
	if api.call.Method != "call" || api.call.Serves == nil || api.call.Serves.Key != "subcommand:own" || api.call.Serves.Caller != own.Key {
		t.Errorf("the api serves %+v", api.call)
	}
}
