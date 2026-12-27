package main

import (
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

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
