package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// TestTheNodesOfACall (D-ROLE-7, D-PLUG-5): a request finds a node of the project first, then one of the local
// document as it stands, and outside a project the latter alone.
func TestTheNodesOfACall(t *testing.T) {
	project := inUse(t)
	file := documentHost(t, "mine: {description: here}\nweb: {description: of this host}\n")
	pickyCandies(t)
	const found, none = "found", "no node"
	inside, outside := &loadOutcome{project: project}, &loadOutcome{err: errors.Join(noProjectError{"/tmp"})}
	for _, c := range []struct {
		name  string
		in    *loadOutcome
		ref   spec.Ref
		local string // what the local document holds from here on
		want  string // found, none, or what the error says
		inIt  bool   // in the project
	}{
		{name: "a node of the project", in: inside, ref: "lib.base", want: found, inIt: true},
		{name: "one name in both", in: inside, ref: "web", want: found, inIt: true},
		{name: "a node of the local document", in: inside, ref: "mine", want: found},
		{name: "a node of neither", in: inside, ref: "nowhere", want: none, inIt: true},
		{name: "a project that is not validated yet", ref: "mine", want: "not validated yet"},
		{name: "outside a project", in: outside, ref: "web", want: found},
		{name: "a node of neither, outside", in: outside, ref: "lib.base", want: none},
		{name: "a project that is not valid", in: &loadOutcome{err: errors.New("no")}, ref: "mine", want: "the project is not valid"},
		{name: "written since", in: inside, ref: "new", local: "new: {description: d}\n", want: found},
		{name: "taken out since", in: inside, ref: "mine", want: none, inIt: true},
		{name: "a local document that does not load", in: inside, ref: "mine", local: "mine: {desc: d}\n", want: "the local document does not load"},
		{name: "a node of the project beside it", in: inside, ref: "web", want: found, inIt: true},
	} {
		if c.local != "" {
			if err := os.WriteFile(file, []byte(c.local), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		theProject.outcome.Store(c.in)
		load, n, err := hostCoreCall{Context: inTheProject(t)}.node("project", c.ref)
		if c.want != found && c.want != none {
			if c.in != nil && status.Code(callerror.Answer(err)) != codes.FailedPrecondition || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want unmet: %s", c.name, err, c.want)
			}
			continue
		}
		if err != nil || (n != nil) != (c.want == found) || (load == project) != c.inIt {
			t.Errorf("%s: %v, %v, in the project %v; want %s", c.name, n, err, load == project, c.want)
		}
	}
}

// TestOutsideAProjectTheLocalDocumentAnswers (D-PLUG-5): `project` gives a node of it as its kind resolves it, and a
// name it does not have is refused with the nearest one.
func TestOutsideAProjectTheLocalDocumentAnswers(t *testing.T) {
	inUse(t)
	documentHost(t, "mine: {description: here}\n")
	pickyCandies(t)
	theProject.outcome.Store(&loadOutcome{err: noProjectError{"/tmp"}})
	ctx, header := asking(t, servingPlugin{Key: "demo@v1", Provide: []spec.Key{"subcommand:demo"}}, "subcommand:demo", "")
	out, err := hostProjectRow(ctx, []byte(`{"identity":"mine"}`), header)
	var got spec.Resolved
	if err != nil || json.Unmarshal(out, &got) != nil || got.Kind != "candy" || got.Value["picked"] != "mine" {
		t.Errorf("mine = %s, %v", out, err)
	}
	if out, err := hostProjectRow(ctx, []byte(`{"identity":"mina"}`), header); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), `"mine"`) {
		t.Errorf("a name it does not have: %s, %v", out, err)
	}
}

// askingKind is a kind that asks core for the value of a node, and for the state of some, while it validates.
type askingKind struct {
	pb.CharlyClient
	caller string
	about  []spec.Ref
	value  []error
	state  []map[spec.Ref]error
}

func (k *askingKind) Validate(_ context.Context, in *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	ctx := withHostCaller(context.Background(), k.caller)
	_, err := hostProjectRow(ctx, fmt.Appendf(nil, `{"identity":%q}`, k.about[0]), in.GetHeaderJson())
	k.value = append(k.value, err)
	call, err := servedCall(ctx, "get", in.GetHeaderJson())
	said := map[spec.Ref]error{}
	for _, ref := range k.about {
		said[ref] = errors.Join(err, call.permit("get", spec.StorePermits["state"], ref))
	}
	k.state = append(k.state, said)
	return &pb.ValidateOutput{Validate: []byte(`{"diagnostic":[]}`)}, nil
}

// TestAValidateFindsNodesAndNoValue (D-ROLE-7, D-ROLE-8): a plugin that serves a `validate` has the state of its own
// deployments, of the load being validated too, and is told at once that no node has a value yet.
func TestAValidateFindsNodesAndNoValue(t *testing.T) {
	documentHost(t, "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\nmine: {pod: {description: d, from: store}}\n")
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	pod := hostPlugin(t, "kind:pod")
	kind := &askingKind{caller: pod.Key, about: []spec.Ref{"mine", "ours", "store", "nowhere"}}
	knowCaller(t, servingPlugin{Key: pod.Key, Provide: []spec.Key{"kind:pod"}})
	running(t, pod.Key, kind, "kind:pod", "validate")
	project, _ := loadOf(t, "ours: {pod: {description: d, from: lib.base}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	project.ask = askKind
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	theProject.outcome.Store(nil)
	if err := project.validate(inTheProject(t), nil); err != nil {
		t.Fatal(err)
	}
	if len(kind.state) != 2 { // the pod of the project, and that of the local document, loaded for the first question
		t.Fatalf("the kind was asked %d times, want 2", len(kind.state))
	}
	for i, said := range kind.state {
		if err := kind.value[i]; status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), "while nodes are validated") {
			t.Errorf("the value of a node while validating: %v", err)
		}
		for ref, own := range map[spec.Ref]bool{"mine": true, "ours": true, "store": false, "nowhere": false} {
			if err := said[ref]; (err == nil) != own {
				t.Errorf("the state of %s while validating: %v", ref, err)
			}
		}
	}
}

// TestAVerdictIsKeptOnlyWhenNoKindAsked (D-LOAD-4): what core answers a kind depends on more than the load it judges, so
// the next load of the same digest puts it to the kind again.
func TestAVerdictIsKeptOnlyWhenNoKindAsked(t *testing.T) {
	inUse := &loadOutcome{project: inUse(t)}
	file := documentHost(t, "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\nmine: {pod: {description: d, from: store}}\n")
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	pod := hostPlugin(t, "kind:pod")
	knowCaller(t, servingPlugin{Key: pod.Key, Provide: []spec.Key{"kind:pod"}})
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	judged := func() {
		t.Helper()
		load, err := linkLocalDocument(inTheProject(t), file, data)
		if err != nil {
			t.Fatal(err)
		}
		if !load.revs {
			t.Fatal("no verdict on this load is ever kept")
		}
		if err := load.validateKept(inTheProject(t)); err != nil {
			t.Fatal(err)
		}
	}

	kind := &askingKind{caller: pod.Key, about: []spec.Ref{"app"}}
	running(t, pod.Key, kind, "kind:pod", "validate")
	theProject.outcome.Store(inUse)
	judged()
	theProject.outcome.Store(&loadOutcome{err: noProjectError{"/tmp"}})
	judged()
	if len(kind.state) != 2 {
		t.Errorf("a kind that asks core judged %d times, want 2", len(kind.state))
	}

	running(t, pod.Key, pickyKind{}, "kind:pod", "validate")
	judged()
	running(t, pod.Key, kind, "kind:pod", "validate")
	judged()
	if len(kind.state) != 2 {
		t.Error("the verdict of a kind that asked nothing was not kept")
	}

	// The first question about the project has the local document judged too, and the kind asks about that as well.
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	project, _ := loadOf(t, "ours: {pod: {description: d, from: lib.base}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	project.ask = askKind
	theProject.outcome.Store(nil)
	if err := project.validate(inTheProject(t), nil); err != nil {
		t.Fatal(err)
	}
	before := len(kind.state)
	judged()
	if before != 4 || len(kind.state) != 5 {
		t.Errorf("the kind judged %d times and then %d, want 4 and 5: a verdict reached while another load was judged was kept", before, len(kind.state))
	}
}

// TestARequestThatFailsIsAskedToo (D-LOAD-4): that the state of the host cannot be read is an answer of core as well.
func TestARequestThatFailsIsAskedToo(t *testing.T) {
	load, before := &loadedProject{}, hostStateStore
	t.Cleanup(func() { hostStateStore = before })
	hostStateStore = func() (*statestore.Store, error) { return nil, errors.New("no state root") }
	plugin := servingPlugin{Key: "demo@v1", Provide: []spec.Key{"kind:pod"}}
	knowCaller(t, plugin)
	id := strings.Repeat("1", 32)
	t.Cleanup(func() { forgetCoreCall(id) })
	recordCoreCall(id, hostCoreCall{Key: "kind:pod", Context: context.WithValue(inTheProject(t), validatingKey{}, []*loadedProject{load})})
	_, err := coreHostServerFor(plugin.Key).Get(t.Context(), &pb.GetInput{
		Get: []byte(`{"state":{"identity":"mine","name":"room"}}`), HeaderJson: fmt.Appendf(nil, `{"call_id":%q,"key":"kind:pod","project":%q,"deadline":"60s","grace":"10s"}`, id, aProject)})
	if status.Code(err) != codes.Unavailable || !load.asked.Load() {
		t.Errorf("%v, and the load counts as asked: %v", err, load.asked.Load())
	}
}

// TestAPutIsJudgedByTheNewDocument (D-ROLE-7): a kind that asks while a new local document is validated finds the nodes
// of the project and those of the new document, and none that only the document in its place has.
func TestAPutIsJudgedByTheNewDocument(t *testing.T) {
	const document = "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\n%s: {pod: {description: d, from: store}}\n"
	documentHost(t, fmt.Sprintf(document, "old"))
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	pod := hostPlugin(t, "kind:pod")
	deployed(t, map[spec.Ref]string{"app": pod.Key})
	kind := &askingKind{caller: pod.Key, about: []spec.Ref{"new", "old", "app"}}
	knowCaller(t, servingPlugin{Key: pod.Key, Provide: []spec.Key{"kind:pod"}})
	running(t, pod.Key, kind, "kind:pod", "validate")
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.put(fmt.Sprintf(document, "new"), read); err != nil {
		t.Fatal(err)
	}
	if len(kind.state) != 1 {
		t.Fatalf("the kind was asked %d times, want once", len(kind.state))
	}
	if said := kind.state[0]; said["new"] != nil || said["app"] != nil || status.Code(said["old"]) != codes.PermissionDenied {
		t.Errorf("while the new document is judged: %v", said)
	}
}

// TestALocalDocumentIsLoadedAgainWhenAnImportChanges (D-LOAD-4): its own bytes are the same.
func TestALocalDocumentIsLoadedAgainWhenAnImportChanges(t *testing.T) {
	inUse(t)
	lib := writeTree(t, map[string]string{"charly.yml": "repo: acme/lib\ntool: {description: a tool}\n"})
	documentHost(t, "import: {lib: {path: "+lib+"}}\nmine: {description: d, require: [lib.tool]}\n")
	pickyCandies(t)
	call := hostCoreCall{Context: inTheProject(t)}
	first, n, err := call.node("project", "lib.tool")
	if err != nil || n == nil {
		t.Fatalf("lib.tool = %v, %v", n, err)
	}
	if again, _, err := call.node("project", "mine"); err != nil || again != first {
		t.Errorf("nothing changed, and it is another load: %v", err)
	}
	if err := os.WriteFile(filepath.Join(lib, "charly.yml"), []byte("repo: acme/lib\ntool: {description: a tool}\nnew: {description: d}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, n, err := call.node("project", "lib.new"); err != nil || n == nil {
		t.Errorf("a node the import has now: %v, %v", n, err)
	}
}

// TestADriverReachesTheDeploymentsItDrives (D-ROLE-7, D-DRV-1): the plugin of the driver the host selects has the state
// and the venue of a deployment as the plugin of its kind does, and that of another driver has neither. The driver of a cluster has those of the inner nodes
// its row names, the pods and vms, and not of an agent there nor of a node beside it; where
// another driver drives the cluster itself, that one has them.
func TestADriverReachesTheDeploymentsItDrives(t *testing.T) {
	documentHost(t, "driver: {pod: podman, kubernetes: kind, agent: pi}\n")
	driving := func(word, definition string) servingPlugin {
		p := builtinOf(schemaPlugin(word, definition+": {}\n", spec.Key("driver:"+word)))
		builtinPlugins = append(builtinPlugins, p)
		return servingPlugin{Key: p.Repo + "@" + string(p.Rev), Provide: []spec.Key{spec.Key("driver:" + word)}}
	}
	selected, other := driving("podman", "#PodmanDriver"), driving("docker", "#DockerDriver")
	cluster, agent := driving("kind", "#KindDriver"), driving("pi", "#PiDriver")
	deployed(t, map[spec.Ref]string{
		"web": "pod@v1", "web.inner": "pod@v1", "host": "vm@v1",
		"cluster": "kubernetes@v1", "cluster.app": "pod@v1", "cluster.vm": "vm@v1", "cluster.helper": "agent@v1", "beside": "pod@v1",
		"host.cluster": "kubernetes@v1", "host.cluster.app": "pod@v1",
	})
	named := theProject.outcome.Load().project.named
	named["web.inner"].Parent = named["web"]
	for _, ref := range []spec.Ref{"cluster.app", "cluster.vm", "cluster.helper", "beside"} {
		named[ref].Parent = named["cluster"]
	}
	named["beside"].IsBeside = true
	named["host.cluster"].Parent, named["host.cluster.app"].Parent = named["host"], named["host.cluster"]
	for _, ref := range []spec.Ref{"cluster", "host.cluster"} {
		named[ref].Project.kinds.Kinds["kubernetes"] = kindRow{Deployment: true, Drive: []string{"pod", "vm"}}
	}
	named["host"].Project.kinds.Kinds["vm"] = kindRow{Deployment: true, Drive: []string{"kubernetes"}}
	for _, c := range []struct {
		by    servingPlugin
		owned map[spec.Ref]bool
	}{
		{selected, map[spec.Ref]bool{"web": true, "web.inner": true, "host": false, "nowhere": false, "cluster": false, "cluster.app": false, "beside": true}},
		{other, map[spec.Ref]bool{"web": false, "web.inner": false, "host": false}},
		{cluster, map[spec.Ref]bool{"web": false, "host": false, "cluster": true, "cluster.app": true, "cluster.vm": true, "cluster.helper": false, "beside": false, "host.cluster": false, "host.cluster.app": false}},
		{agent, map[spec.Ref]bool{"cluster.app": false, "cluster.helper": true}},
	} {
		key := string(c.by.Provide[0])
		ctx, header := asking(t, c.by, key, "")
		scope := hostCallScope(ctx, "get", header)
		for ref, owned := range c.owned {
			if scope.OwnsKind(ref) != owned {
				t.Errorf("%s: the state of %s is its own = %v", key, ref, !owned)
			}
			if _, _, err := permittedVenue(ctx, ref, header); (err == nil) != owned {
				t.Errorf("%s: exec in %s: %v", key, ref, err)
			}
		}
	}
}

// TestAPluginReachesItsDeploymentsOfTheLocalDocument (D-ROLE-7): the state and the venue of a deployment written there
// are those of the plugin that serves its kind, and of no other.
func TestAPluginReachesItsDeploymentsOfTheLocalDocument(t *testing.T) {
	inUse(t)
	documentHost(t, "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\nmine: {pod: {description: d, from: store}}\n")
	candy, pod := builtinCandy(t), hostPlugin(t, "kind:pod")
	running(t, candy.Key, pickyKind{}, "kind:candy", "validate")
	running(t, pod.Key, pickyKind{}, "kind:pod", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	for _, c := range []struct {
		caller servingPlugin
		key    string
		owned  map[spec.Ref]bool
	}{
		{pod, "kind:pod", map[spec.Ref]bool{"mine": true, "store": false, "web": false, "nowhere": false}},
		{candy, "kind:candy", map[spec.Ref]bool{"mine": false, "store": false}},
	} {
		c.caller.Provide = []spec.Key{spec.Key(c.key)}
		ctx, header := asking(t, c.caller, c.key, "")
		scope := hostCallScope(ctx, "get", header)
		for ref, owned := range c.owned {
			if scope.OwnsKind(ref) != owned {
				t.Errorf("%s: the state of %s is its own = %v", c.key, ref, !owned)
			}
			if _, _, err := permittedVenue(ctx, ref, header); (err == nil) != owned {
				t.Errorf("%s: exec in %s: %v", c.key, ref, err)
			}
		}
	}
}

// TestAnInnerDeploymentWhoseDriverIsUnknown (D-ROLE-7): the venue of a deployment is open to the plugin of any one written
// in it, also when nothing serves the driver of another one there. That is the answer only when none permits the call.
func TestAnInnerDeploymentWhoseDriverIsUnknown(t *testing.T) {
	documentHost(t, "driver: {vm: libvirt}\n")
	driver := builtinOf(schemaPlugin("podman", "#PodmanDriver: {}\n", "driver:podman"))
	builtinPlugins = append(builtinPlugins, driver)
	caller := servingPlugin{Key: driver.Repo + "@" + string(driver.Rev), Provide: []spec.Key{"driver:podman"}}
	ctx, header := asking(t, caller, "driver:podman", "")
	for name, c := range map[string]struct {
		served map[spec.Ref]string
		code   codes.Code
	}{
		"one beside it is the caller's":  {map[spec.Ref]string{"web": "agent@v1", "web.a": "vm@v1", "web.b": "pod@v1"}, codes.OK},
		"the outer one is the caller's":  {map[spec.Ref]string{"web": "pod@v1", "web.a": "vm@v1"}, codes.OK},
		"none is the caller's":           {map[spec.Ref]string{"web": "candy@v1", "web.a": "vm@v1"}, codes.FailedPrecondition},
		"none is, and each one is known": {map[spec.Ref]string{"web": "candy@v1", "web.a": "candy@v1"}, codes.PermissionDenied},
	} {
		deployed(t, c.served)
		for _, n := range theProject.outcome.Load().project.named {
			if n.Kind == "candy" {
				n.Project.kinds.Kinds["candy"] = kindRow{}
			}
		}
		if _, _, err := permittedVenue(ctx, "web", header); status.Code(callerror.Answer(err)) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	documentHost(t, "driver: {vm: nowhere}\n")
	deployed(t, map[spec.Ref]string{"web.a": "vm@v1"})
	builtinPlugins = append(builtinPlugins, driver)
	if _, _, err := permittedVenue(ctx, "web.a", header); err == nil || !strings.Contains(err.Error(), "driver.vm: is none of") {
		t.Errorf("a selection that is no driver: %v", err)
	}
	documentHost(t, "driver: [\n")
	if _, _, err := permittedVenue(ctx, "web.a", header); err == nil || !strings.Contains(err.Error(), "yaml") {
		t.Errorf("a local document that is none: %v", err)
	}
}

// TestALocalDocumentThatDoesNotLoadIsTold (D-ROLE-7): a request about a node hears that, and not that the node is missing
// or not its own. A request that names no node loads nothing.
func TestALocalDocumentThatDoesNotLoadIsTold(t *testing.T) {
	inUse(t)
	file := documentHost(t, "")
	pod := servingPlugin{Key: "pod@v1", Provide: []spec.Key{"kind:pod"}}
	ctx, header := asking(t, pod, "kind:pod", "")
	call, err := servedCall(ctx, "get", header)
	if err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func() error{
		"it is wrong":       func() error { return os.WriteFile(file, []byte("mine: [\n"), 0o600) },
		"it cannot be read": func() error { return os.Mkdir(file, 0o700) },
	} {
		if err := errors.Join(os.RemoveAll(file), spoil()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := permittedVenue(ctx, "mine", header); err == nil || !strings.Contains(err.Error(), "the local document does not load") {
			t.Errorf("%s: %v", name, err)
		}
		for _, permission := range []string{"project_node", "own_deployment"} {
			if permitted, err := call.has(permission, "get", ""); permitted || err != nil {
				t.Errorf("%s: %s about no node = %v, %v", name, permission, permitted, err)
			}
		}
	}
	withoutAHome(t)
	if _, _, err := permittedVenue(ctx, "mine", header); err == nil || !strings.Contains(err.Error(), "resolve config root") {
		t.Errorf("a host without a place for it: %v", err)
	}
}
