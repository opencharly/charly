package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// changeDriver is the driver plugin of the change-row tests: it answers realize, capture and restore with the arms
// and the output it was given, transition with #Done, and records the input each call carried.
type changeDriver struct {
	pb.CharlyClient
	mu       sync.Mutex
	realized []spec.RealizeInput
	moved    []spec.TransitionInput
	captured []spec.CaptureInput
	granted  []spec.GrantInput
	restored []spec.RestoreInput
	arms     []string
	venue    string // the #RealizeOutput of realize
	artifact string // the #CaptureOutput of capture
	err      error
	moving   func() // what happens while it moves a deployment
	states   map[spec.Ref]string
	status   func(identity spec.Ref) (string, error) // its answer in place of the state it moved a deployment to
	asked    []spec.Ref                              // whose status it was asked for
}

// Status answers `absent` of a deployment that it did not realize.
func (d *changeDriver) Status(_ context.Context, in *pb.StatusInput, _ ...grpc.CallOption) (*pb.StatusOutput, error) {
	var got spec.NodeInput
	if err := json.Unmarshal(in.GetStatus(), &got); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, got.Identity)
	state := cmp.Or(d.states[got.Identity], "absent")
	if d.status != nil {
		var err error
		if state, err = d.status(got.Identity); err != nil {
			return nil, err
		}
	}
	return &pb.StatusOutput{Status: fmt.Appendf(nil, `{"state":%q}`, state)}, nil
}

// is keeps what the driver did: one that failed to realize or to start a deployment may have left it running.
func (d *changeDriver) is(identity spec.Ref, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.states == nil {
		d.states = map[spec.Ref]string{}
	}
	if d.err == nil || state == "running" {
		d.states[identity] = state
	}
}

func (d *changeDriver) frames(reply string) []*pb.StreamFrame {
	frames := make([]*pb.StreamFrame, 0, len(d.arms)+1)
	for _, arm := range d.arms {
		frames = append(frames, &pb.StreamFrame{StreamJson: []byte(arm)})
	}
	if reply != "" {
		frames = append(frames, &pb.StreamFrame{ReplyJson: []byte(reply)})
	}
	return frames
}

func (d *changeDriver) Realize(_ context.Context, in *pb.RealizeInput, _ ...grpc.CallOption) (pb.Charly_RealizeClient, error) {
	var got spec.RealizeInput
	if err := json.Unmarshal(in.GetRealize(), &got); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.realized = append(d.realized, got)
	d.mu.Unlock()
	d.is(got.Identity, "running")
	reply := d.venue
	if reply == "" {
		reply = `{"venue":{"container":{"driver":"podman","name":"c1"},"access":["exec"]}}`
	}
	return &logStream{frames: d.frames(reply), err: d.err}, nil
}

func (d *changeDriver) Grant(_ context.Context, in *pb.GrantInput, _ ...grpc.CallOption) (*pb.GrantOutput, error) {
	var got spec.GrantInput
	if err := json.Unmarshal(in.GetGrant(), &got); err != nil {
		return nil, err
	}
	d.granted = append(d.granted, got)
	return &pb.GrantOutput{Grant: []byte(`{"item":[{"type":"device","name":"kvm","grant":{"path":"/dev/kvm"}}]}`)}, nil
}

func (d *changeDriver) Transition(_ context.Context, in *pb.TransitionInput, _ ...grpc.CallOption) (*pb.TransitionOutput, error) {
	var got spec.TransitionInput
	if err := json.Unmarshal(in.GetTransition(), &got); err != nil {
		return nil, err
	}
	d.moved = append(d.moved, got)
	if moving := d.moving; moving != nil {
		d.moving = nil
		moving()
	}
	d.is(got.Identity, got.To)
	if d.err != nil {
		return nil, d.err
	}
	return &pb.TransitionOutput{Transition: []byte(`{}`)}, nil
}

func (d *changeDriver) Capture(_ context.Context, in *pb.CaptureInput, _ ...grpc.CallOption) (pb.Charly_CaptureClient, error) {
	var got spec.CaptureInput
	if err := json.Unmarshal(in.GetCapture(), &got); err != nil {
		return nil, err
	}
	d.captured = append(d.captured, got)
	reply := d.artifact
	if reply == "" {
		reply = `{"artifact":{"form":"image","digest":"sha256:` + strings.Repeat("a", 64) + `"}}`
	}
	return &logStream{frames: d.frames(reply), err: d.err}, nil
}

func (d *changeDriver) Restore(_ context.Context, in *pb.RestoreInput, _ ...grpc.CallOption) (pb.Charly_RestoreClient, error) {
	var got spec.RestoreInput
	if err := json.Unmarshal(in.GetRestore(), &got); err != nil {
		return nil, err
	}
	d.restored = append(d.restored, got)
	return &logStream{frames: d.frames(`{}`), err: d.err}, nil
}

// changeProject is a project with a deployment node `app` (kind pod) and a candy `web` it is made from, a running
// driver plugin serving the change rows for the `podman` driver, a state root of its own and a command whose call
// asks core for them.
func changeProject(t *testing.T, driver *changeDriver, methods ...spec.Word) (*loadedProject, context.Context, []byte) {
	t.Helper()
	return changeProjectOf(t, "app: {pod: {description: d, from: web}}\nweb: {description: d, from: lib.base}\n", driver, methods...)
}

// changeProjectOf is changeProject with these documents of the root instead of `app` and `web`.
func changeProjectOf(t *testing.T, root string, driver pb.CharlyClient, methods ...spec.Word) (*loadedProject, context.Context, []byte) {
	t.Helper()
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: "driver: {vm: krun}\n"}))
	aStateRoot(t)
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	krun := builtinPlugin{Repo: "github.com/opencharly/plugin-krun", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("krun:\n  module: m\n  provide: {driver: {krun: {}}}\n")},
	}}
	vm := builtinOf(schemaPlugin("vm", `#VmKind: {create: {schema.#MachineFields...}, top: ["create"], admit: [], beside: ["pod"]}`+"\n", "kind:vm"))
	builtinPlugins = append(schemaBuiltins(), podman, krun, vm)
	if env := slices.IndexFunc(before, func(p builtinPlugin) bool { return p.Repo == "github.com/opencharly/plugin-env" }); env >= 0 {
		builtinPlugins = append(builtinPlugins, before[env])
	}
	running(t, pluginKey(podman.Repo, "b0"), driver, "driver:podman", methods...)
	running(t, pluginKey(krun.Repo, "b0"), driver, "driver:krun", methods...)

	p, _ := loadWith(t, builtinPlugins, root, "base: {source: {url: 'https://example.com/x'}}\n")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:x"}, APIs: []spec.Word{"x"}}, "subcommand:x", "")
	return p, ctx, header
}

// TestTheRealizeRowRunsTheStagesAndAnswersTheVenue (D-ROLE-7, D-DRV-1, D-PROTO-10): core checks the #NodeRequest,
// derives the deployment from the load, runs the stages through the sequencer, calls the driver the load selects
// and answers its #RealizeOutput, with each arm of the driver's stream handed on.
func TestTheRealizeRowRunsTheStagesAndAnswersTheVenue(t *testing.T) {
	driver := &changeDriver{arms: []string{`{"chunk":{"stream":"stdout","data":"aGVsbG8K"}}`}}
	p, ctx, header := changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	var arms []string
	reply, err := hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"app"}`), header, func(arm []byte) error {
		arms = append(arms, string(arm))
		return nil
	})
	if err != nil || !slices.Equal(arms, driver.arms) {
		t.Fatalf("output %q, arms %q, %v", reply, arms, err)
	}
	var out spec.RealizeOutput
	if err := json.Unmarshal(reply, &out); err != nil || out.Venue["container"].(map[string]any)["name"] != "c1" {
		t.Errorf("the answer %s: %v", reply, err)
	}
	if len(driver.realized) != 1 {
		t.Fatalf("the driver was asked %d times", len(driver.realized))
	}
	in := driver.realized[0]
	ref, ok := in.Reference["web"]
	if in.Identity != p.refs[p.named["app"]] || in.Body["description"] != "d" || in.Body["from"] != "web" || in.Driver["pod"] != "podman" ||
		!ok || ref.Value["resolved"] != "web" || ref.Kind != "candy" {
		t.Errorf("the driver was asked %+v", in)
	}
}

// TestARealizationBindsWhatTheLoadSolved (D-CAP-3, D-CAP-4, D-DEP-5): the driver grants what the host gives and gets the
// bindings that plugin-env makes; the state keeps them, and the use that goes without. A deployment whose need nothing
// provides is not realized.
func TestARealizationBindsWhatTheLoadSolved(t *testing.T) {
	const db = "db: {description: d, provide: {env: {DB: {value: x}}}}\n"
	const web = "web: {description: d, from: lib.base, REQUIRE need: {env: {DB: {}}, device: {kvm: {}}}, use: {env: {MODE: {default: fast}, TOKEN: {}}}}\napp: {pod: {description: d, from: web}}\n"
	driver := &changeDriver{}
	_, ctx, header := changeProjectOf(t, db+strings.Replace(web, "REQUIRE", "require: [db],", 1), driver, opRealize, opTransition, "grant")
	if _, err := hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"app"}`), header, nil); err != nil {
		t.Fatal(err)
	}
	if got := jsonOf(t, driver.granted[0].Need) + jsonOf(t, driver.granted[0].Use); got != `{"device":{"kvm":{"exclusive":false}}}null` {
		t.Errorf("the driver was asked to grant %s", got)
	}
	if got := jsonOf(t, driver.realized[0].Binding); got != `[{"env":{"value":"x"},"name":"DB"},{"env":{"value":"fast"},"name":"MODE"}]` {
		t.Errorf("the driver got the bindings %s", got)
	}
	host := &stageHost{}
	var bound, without spec.Opaque
	for name, into := range map[spec.Name]*spec.Opaque{"bindings": &bound, "without": &without} {
		if ok, err := host.Recorded("app", name, into); err != nil || !ok {
			t.Fatalf("%s: %v, %v", name, ok, err)
		}
	}
	if got := jsonOf(t, without); len(bound) != 2 || got != `{"use":[{"name":"TOKEN","node":"web","type":"env"}]}` {
		t.Errorf("the state has the bindings %v and the uses without %s", bound, got)
	}

	driver = &changeDriver{}
	_, ctx, header = changeProjectOf(t, strings.Replace(web, "REQUIRE", "", 1), driver, opRealize, opTransition, "grant")
	if _, err := hostChangeRow(ctx, opRealize, "kind:pod", []byte(`{"identity":"app"}`), header, nil); err == nil || !strings.Contains(err.Error(), "no node provides the env DB") || len(driver.granted) > 0 {
		t.Errorf("without the provide, and after %d grants: %v", len(driver.granted), err)
	}
}

// TestARealizationAsksTheRowOfItsDriver (D-CAP-9, D-VAL-32): the driver of the vm has no network. A need of one ends the
// realization, and a use goes without.
func TestARealizationAsksTheRowOfItsDriver(t *testing.T) {
	for under, want := range map[string]string{"need": "driver krun lists no network", "use": ""} {
		driver := &changeDriver{}
		_, ctx, header := changeProjectOf(t, "app: {vm: {description: d, from: lib.base, "+under+": {network: {shop: {}}}}, side: {pod: {description: d, from: lib.base, provide: {network: {shop: {}}}}}}\n", driver, opRealize, "grant")
		_, err := hostChangeRow(ctx, opRealize, "kind:vm", []byte(`{"identity":"app"}`), header, nil)
		if want == "" && (err != nil || len(driver.realized) != 1 || len(driver.realized[0].Binding) > 0) || want != "" && (status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), want) || len(driver.realized) > 0) {
			t.Errorf("%s: %v, realized %+v", under, err, driver.realized)
		}
	}
}

// TestTheTransitionRowMovesTheDeployment (D-ROLE-7, D-DEP-4): core checks the #TransitionRequest, derives the
// deployment from the load, calls the driver the load selects with #TransitionInput and answers #Done.
func TestTheTransitionRowMovesTheDeployment(t *testing.T) {
	driver := &changeDriver{}
	p, ctx, header := changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	reply, err := hostChangeRow(ctx, opTransition, "kind:pod", []byte(`{"identity":"app","to":"running"}`), header, nil)
	if err != nil || string(reply) != `{}` {
		t.Fatalf("output %q, %v", reply, err)
	}
	if len(driver.moved) != 1 || driver.moved[0].Identity != p.refs[p.named["app"]] || driver.moved[0].To != "running" || driver.moved[0].Body["description"] != "d" {
		t.Errorf("the driver was asked %+v", driver.moved)
	}
}

// TestTheCaptureRowAnswersTheArtifact (D-CAPTURE-4, D-ROLE-7): core calls the driver's capture with the scope of the
// #CaptureRequest and answers its #CaptureOutput.
func TestTheCaptureRowAnswersTheArtifact(t *testing.T) {
	driver := &changeDriver{arms: []string{`{"chunk":{"stream":"stdout","data":"aGk="}}`}}
	_, ctx, header := changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	reply, err := hostChangeRow(ctx, opCapture, "kind:pod", []byte(`{"identity":"app","capture":"process"}`), header, func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var out spec.CaptureOutput
	if err := json.Unmarshal(reply, &out); err != nil || out.Artifact.Form != "image" || out.Artifact.Digest == "" {
		t.Errorf("the answer %s: %v", reply, err)
	}
	if len(driver.captured) != 1 || driver.captured[0].Capture != "process" || driver.captured[0].Identity != "app" {
		t.Errorf("the driver was asked %+v", driver.captured)
	}
}

// TestTheRestoreRowNamesItsMissingDerivation (D-CAPTURE-5): core keeps no capture record or artifact yet, so the
// caller's `from` cannot become the driver's #RestoreInput and the row says so, without calling any driver.
func TestTheRestoreRowNamesItsMissingDerivation(t *testing.T) {
	driver := &changeDriver{}
	_, ctx, header := changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	_, err := hostChangeRow(ctx, opRestore, "kind:pod", []byte(`{"identity":"app","from":"shot"}`), header, nil)
	if status.Code(callerror.Answer(err)) != codes.FailedPrecondition || err == nil || !strings.Contains(err.Error(), `the capture "shot" has no recorded artifact in core yet`) {
		t.Errorf("%v", err)
	}
	if len(driver.restored) != 0 {
		t.Errorf("the driver was asked %+v", driver.restored)
	}
}

// TestTheChangeRowRefusesWhatItMayNotCall (D-ROLE-7, D-PROTO-6): a request outside its definition, about a node of
// another kind, about a node that is no deployment, about a node of no call's project, a driver key, and a call
// that is resolving or validating are all refused, and the driver is never called.
func TestTheChangeRowRefusesWhatItMayNotCall(t *testing.T) {
	driver := &changeDriver{}
	_, ctx, header := changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	for name, c := range map[string]struct {
		method, key, request string
		code                 codes.Code
		want                 string
	}{
		"a field the request does not name": {opRealize, "kind:pod", `{"identity":"app","body":{}}`, codes.InvalidArgument, "callerRequest.realize"},
		"a node of another kind":            {opRealize, "kind:vm", `{"identity":"app"}`, codes.InvalidArgument, "is of the kind pod, not vm"},
		"a node that is no deployment":      {opRealize, "kind:candy", `{"identity":"web"}`, codes.InvalidArgument, "which is no deployment"},
		"a node of no call's project":       {opRealize, "kind:pod", `{"identity":"absent"}`, codes.NotFound, `"absent": it is no node of the call`},
		"a driver key":                      {opRealize, "driver:podman", `{"identity":"app"}`, codes.InvalidArgument, "may not send realize to driver:podman"},
		"an api the candy lists":            {opRealize, "api:x", `{"identity":"app"}`, codes.InvalidArgument, "may not send realize to api:x"},
		"a row core runs no stage for":      {opStatus, "kind:pod", `{"identity":"app"}`, codes.Unavailable, "core runs no stage for it"},
	} {
		if _, err := hostChangeRow(ctx, c.method, c.key, []byte(c.request), header, nil); status.Code(callerror.Answer(err)) != c.code || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %s: %s", name, err, c.code, c.want)
		}
	}
	// a call made while a node is resolved: the recorded call's context carries it (whileResolving(call.Context))
	resolving, end := context.WithCancel(withProject(context.WithValue(t.Context(), resolvingKey{}, true), theProject))
	defer end()
	recordCoreCall("resolving-call", hostCoreCall{Key: "subcommand:x", Context: resolving})
	t.Cleanup(func() { forgetCoreCall("resolving-call") })
	if _, err := hostChangeRow(withHostCaller(resolving, "user@v1"), opRealize, "kind:pod", []byte(`{"identity":"app"}`), []byte(`{"call_id":"resolving-call"}`), nil); status.Code(callerror.Answer(err)) != codes.FailedPrecondition || err == nil || !strings.Contains(err.Error(), "is being resolved") {
		t.Errorf("while resolving: %v", err)
	}
	// a call made while nodes are validated: the recorded call's context carries the load being judged
	validating := withProject(context.WithValue(t.Context(), validatingKey{}, []*loadedProject{{}}), theProject)
	recordCoreCall("validating-call", hostCoreCall{Key: "subcommand:x", Context: validating})
	t.Cleanup(func() { forgetCoreCall("validating-call") })
	if _, err := hostChangeRow(withHostCaller(validating, "user@v1"), opRealize, "kind:pod", []byte(`{"identity":"app"}`), []byte(`{"call_id":"validating-call"}`), nil); status.Code(callerror.Answer(err)) != codes.FailedPrecondition || err == nil || !strings.Contains(err.Error(), "while nodes are validated") {
		t.Errorf("while validating: %v", err)
	}
	if len(driver.realized) != 0 || len(driver.moved) != 0 {
		t.Errorf("the driver was asked realize %d, transition %d times", len(driver.realized), len(driver.moved))
	}
}

// TestTheCommandLockIsNotTakenTwiceByItsStages (D-DEP-4): a command holds the deployment's lock for the whole of its
// mutating row; the stages of the row find the lock already held on the command's context and take none again, and
// their release ends nothing of the command's lock.
func TestTheCommandLockIsNotTakenTwiceByItsStages(t *testing.T) {
	driver := &changeDriver{}
	changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	caller := servingPlugin{Key: "user@v3", Provide: []spec.Key{"subcommand:z"}}
	knowCaller(t, caller)
	held, release, err := holdDeployment(context.Background(), "app")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	ctx := withProject(held, theProject)
	const id = "command-holds-the-lock"
	recordCoreCall(id, hostCoreCall{Key: "subcommand:z", Context: ctx})
	t.Cleanup(func() { forgetCoreCall(id) })
	if _, err := hostChangeRow(withHostCaller(ctx, "user@v3"), opRealize, "kind:pod", []byte(`{"identity":"app"}`), []byte(`{"call_id":"`+id+`"}`), nil); err != nil {
		t.Fatalf("realize under the command's lock: %v", err)
	}
	if again, err := lockDeployment("app"); err == nil {
		_ = again()
		t.Errorf("the stage's release ended the command's lock")
	}
}

// TestAHostCallRunsOnTheContextOfItsRecordedCall (D-PROTO-12, D-DEP-4): the host service's own request context
// carries neither the command's project nor its locks; the row runs on the context recorded when core called the
// plugin, so the stages find the command's lock and the load (D-CONC-1).
func TestAHostCallRunsOnTheContextOfItsRecordedCall(t *testing.T) {
	driver := &changeDriver{}
	changeProject(t, driver, opRealize, opTransition, opCapture, opRestore)
	caller := servingPlugin{Key: "user@v4", Provide: []spec.Key{"subcommand:w"}}
	knowCaller(t, caller)
	held, release, err := holdDeployment(context.Background(), "app")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	const id = "command-context-comes-from-the-record"
	recordCoreCall(id, hostCoreCall{Key: "subcommand:w", Context: withProject(held, theProject)})
	t.Cleanup(func() { forgetCoreCall(id) })
	request := withHostCaller(context.Background(), "user@v4")
	if _, err := hostChangeRow(request, opRealize, "kind:pod", []byte(`{"identity":"app"}`), []byte(`{"call_id":"`+id+`"}`), nil); err != nil {
		t.Fatalf("realize on the recorded command's context: %v", err)
	}
	if len(driver.realized) != 1 {
		t.Errorf("the driver was asked %d times", len(driver.realized))
	}
}
