package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// bindingOwner is the plugin that serves the capability type `env`: it answers `bind` with the one binding it made,
// and keeps the request it was asked with.
type bindingOwner struct {
	pb.UnimplementedCharlyServer
	asked atomic.Int32
	got   atomic.Pointer[pb.BindInput]
}

func (b *bindingOwner) Bind(_ context.Context, in *pb.BindInput) (*pb.BindOutput, error) {
	b.asked.Add(1)
	b.got.Store(in)
	return &pb.BindOutput{Bind: []byte(`{"binding":{"env":{"value":"1"},"name":"URL"}}`)}, nil
}

// TestATypeKeyGoesToItsOwnerInTheLoad (D-ROLE-7, D-CAP-4): a call of a capability type's key (`type:env`) goes to
// the plugin the load resolves that word to for the caller, not to a driver, and its `bind` answer is the binding
// the type returned.
func TestATypeKeyGoesToItsOwnerInTheLoad(t *testing.T) {
	aStateRoot(t)
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-user:v1": {
			"charly.yml":         "plugin: {env: '@github.com/opencharly/plugin-env:v1'}\nuser:\n  module: example.com/user\n  provide: {subcommand: {use: {}}}\n",
			"cue.mod/module.cue": "module: \"example.com/user@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
			"schema/command.cue": "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n// Use it.\n#UseSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({})}\n",
		},
		"github.com/opencharly/plugin-env:v1": {
			"charly.yml":         "plugin-env:\n  module: example.com/env\n  provide: {type: {env: {}}}\n",
			"cue.mod/module.cue": "module: \"example.com/env@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
			"schema/env.cue":     "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#EnvType: {}\n_text: schema.#Text\n",
		},
	})
	dir := writeTree(t, map[string]string{"charly.yml": "plugin: {user: '@github.com/opencharly/plugin-user:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), schemaBuiltins(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(filepath.Join(dir, "none.yml"), func(context.Context, servingPlugin, string, string, spec.Ref, any, any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	owner := &bindingOwner{}
	running(t, "github.com/opencharly/plugin-env@v1", overSocket(t, owner), "type:env", "bind")
	host := newStageHost(inTheProject(t), hostCoreCall{Caller: "github.com/opencharly/plugin-user@v1"}, p, nil)
	if !host.Serves("type:env", "bind") {
		t.Errorf("the capability type's owner is not served")
	}
	raw, err := host.Call(t.Context(), "type:env", "bind", "app", spec.BindInput{
		Need:       spec.BindNeed{Type: "env", Name: "URL", Config: spec.Opaque{}},
		Deployment: "app",
	})
	if err != nil {
		t.Fatalf("bind of the type: %v", err)
	}
	var out spec.BindOutput
	if err := json.Unmarshal(raw, &out); err != nil || out.Binding["env"] == nil {
		t.Errorf("the binding answer %s: %v", raw, err)
	}
	if owner.asked.Load() != 1 || owner.got.Load() == nil {
		t.Fatalf("the type's owner was asked %d times", owner.asked.Load())
	}
	var in spec.BindInput
	if err := json.Unmarshal(owner.got.Load().GetBind(), &in); err != nil || in.Deployment != "app" || in.Need.Type != "env" || in.Need.Name != "URL" {
		t.Errorf("the type's owner was asked %s, %v", owner.got.Load().GetBind(), err)
	}
}

// TestAReceiptTakesTheLockOnceAcrossCalls (D-DEP-4): a receipt that has taken a deployment's lock hands a second call
// a no-op release, so a receipt asked twice keeps its one lock and ends it once (D-CONC-1).
func TestAReceiptTakesTheLockOnceAcrossCalls(t *testing.T) {
	aStateRoot(t)
	host := newStageHost(context.Background(), hostCoreCall{}, nil, nil)
	first, err := host.Lock("app")
	if err != nil {
		t.Fatal(err)
	}
	second, err := host.Lock("app")
	if err != nil {
		t.Fatalf("the second Lock of one receipt: %v", err)
	}
	if err := second(); err != nil {
		t.Errorf("the no-op release: %v", err)
	}
	if again, err := lockDeployment("app"); err == nil {
		_ = again()
		t.Errorf("the no-op release ended the receipt's lock")
	}
	if err := first(); err != nil {
		t.Fatal(err)
	}
	next, err := lockDeployment("app")
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	_ = next()
}

// TestReadyChecksAreTheReadyPhaseOfTheResolvedValue (D-DEP-10, D-CANDY-9): the ready checks are the checks of phase
// `ready` under `step` in the node's resolved value; the checks of the other phases are not ready checks, and a
// value without steps has none.
func TestReadyChecksAreTheReadyPhaseOfTheResolvedValue(t *testing.T) {
	got, err := readyChecks(spec.Opaque{"step": []any{
		map[string]any{"node": "a", "step": map[string]any{"check": "installed", "phase": "artifact", "file": map[string]any{"content": "x"}}},
		map[string]any{"node": "b", "step": map[string]any{"check": "serves its port", "phase": "ready", "file": map[string]any{"content": "x"}}},
		map[string]any{"node": "c", "step": map[string]any{"check": "runs", "phase": "deployment", "file": map[string]any{"content": "x"}}},
	}})
	if err != nil || len(got) != 1 || got[0].Node != "b" || got[0].Step.Check != "serves its port" {
		t.Errorf("the ready checks are %+v, %v", got, err)
	}
	if none, err := readyChecks(spec.Opaque{"description": "no steps"}); err != nil || len(none) != 0 {
		t.Errorf("a value without steps: %+v, %v", none, err)
	}
	if _, err := readyChecks(spec.Opaque{"step": "not a list"}); err == nil {
		t.Errorf("a step that is no list passed")
	}
}

// TestARecordLivesInTheStateRoot (D-DEP-5): a state record of a deployment written through Record is read back by
// Recorded, and a record never written answers false.
func TestARecordLivesInTheStateRoot(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	store := hostStateStore
	t.Cleanup(func() { hostStateStore = store })
	hostStateStore = statestore.OpenDefault
	s := &stageHost{}
	want := map[string]map[string]any{"env": {"key": "type:env", "binding": map[string]any{"name": "URL"}}}
	if err := s.Record("db", "bindings", want); err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]any
	if ok, err := s.Recorded("db", "bindings", &got); err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("the record read back: %v, %v; want %v", got, err, want)
	}
	var none map[string]any
	if ok, err := s.Recorded("db", "active", &none); err != nil || ok {
		t.Errorf("a record never written: %v, %v", ok, err)
	}
	if ok, err := s.Recorded("web", "bindings", &got); err != nil || ok {
		t.Errorf("another deployment's record: %v, %v", ok, err)
	}
}

// TestAGrantWithoutALeaseNeedsNoClaim (D-HW-12): a grant that carries no lease is claimed at once, a grant that
// carries one answers `unavailable` naming the lease World leg (opencharly/charly#1719), and a deployment with no
// lease record in the state root ends cleanly.
func TestAGrantWithoutALeaseNeedsNoClaim(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	s := &stageHost{}
	if err := s.Claim(t.Context(), "db", []spec.GrantItem{{Need: "gpu"}}); err != nil {
		t.Errorf("a grant without a lease: %v", err)
	}
	err := s.Claim(t.Context(), "db", []spec.GrantItem{{Need: "gpu", Lease: &spec.Lease{Resource: "gpu0", Mode: "exclusive"}}})
	if status.Code(callerror.Answer(err)) != codes.Unavailable || err == nil || !strings.Contains(err.Error(), "opencharly/charly#1719") {
		t.Errorf("a grant with a lease: %v", err)
	}
	if err := s.End(t.Context(), "db", "success"); err != nil {
		t.Errorf("a deployment with no lease record: %v", err)
	}
}

// resolveWith answers every kind's resolve with value.
func resolveWith(value spec.Opaque) kindCall {
	return func(_ context.Context, _ servingPlugin, method, _ string, _ spec.Ref, _, out any) error {
		o, ok := out.(*spec.ResolveOutput)
		if !ok {
			return errors.New("no method " + method)
		}
		*o = spec.ResolveOutput{Value: value, Digest: spec.Digest("sha256:" + strings.Repeat("0", 64))}
		return nil
	}
}

// TestReadyRefusesANodeWithAReadyCheckAndAcceptsOneWithout (D-DEP-10, §16.5): a node whose resolved value carries a
// check of phase `ready` answers `unavailable` because core runs no check yet; one whose checks are of another phase
// has none and is ready.
func TestReadyRefusesANodeWithAReadyCheckAndAcceptsOneWithout(t *testing.T) {
	p, _ := loadOf(t, "a: {description: d}\nb: {description: d}\n", "base: {description: d}\n")
	step := func(phase string) spec.Opaque {
		return spec.Opaque{"step": []any{map[string]any{"node": "x", "step": map[string]any{"check": "c", "phase": phase, "file": map[string]any{"content": "x"}}}}}
	}
	p.ask = resolveWith(step("ready"))
	h := &stageHost{ctx: t.Context(), load: p, n: p.named["a"]}
	err := h.Ready(t.Context(), "a", nil)
	if status.Code(callerror.Answer(err)) != codes.Unavailable || err == nil || !strings.Contains(err.Error(), "has 1 ready check(s)") || !strings.Contains(err.Error(), "core runs no check yet") {
		t.Errorf("a node with a ready check: %v", err)
	}
	p.ask = resolveWith(step("artifact"))
	h2 := &stageHost{ctx: t.Context(), load: p, n: p.named["b"]}
	if err := h2.Ready(t.Context(), "b", nil); err != nil {
		t.Errorf("a node whose checks are of another phase: %v", err)
	}
}

// TestEndRefusesADeploymentWithALeaseRecord (D-HW-13): a deployment with a lease record in the state root answers
// `unavailable` naming opencharly/charly#1719's lease World leg; another deployment without one ends cleanly.
func TestEndRefusesADeploymentWithALeaseRecord(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CHARLY_STATE_HOME", state)
	dir := filepath.Join(state, "leases")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db.gpu0.json"), []byte(`{"claimant":"db","resource":"gpu0","mode":"exclusive","progress":"held"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &stageHost{}
	err := s.End(t.Context(), "db", "success")
	if status.Code(callerror.Answer(err)) != codes.Unavailable || err == nil || !strings.Contains(err.Error(), "opencharly/charly#1719") || !strings.Contains(err.Error(), "gpu0") {
		t.Errorf("a deployment with a lease record: %v", err)
	}
	if err := s.End(t.Context(), "web", "success"); err != nil {
		t.Errorf("another deployment: %v", err)
	}
}
