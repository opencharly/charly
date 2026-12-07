package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// The RenderService template-render matrix lives in
// candy/plugin-init/render_service_unit_test.go; charly core holds no front door to that render
// logic (sdk/deploykit's renderSeamCaller.renderService reaches it via direct InvokeProvider peer
// dispatch). The two tests below cover spec.ServiceEntry's own pure methods.

func TestServiceEntryIsPackaged(t *testing.T) {
	packaged := &spec.ServiceEntry{UsePackaged: "foo.service"}
	custom := &spec.ServiceEntry{Exec: "/bin/foo"}
	if !packaged.IsPackaged() {
		t.Errorf("packaged entry should return IsPackaged=true")
	}
	if custom.IsPackaged() {
		t.Errorf("custom entry should return IsPackaged=false")
	}
	var nilEntry *spec.ServiceEntry
	if nilEntry.IsPackaged() {
		t.Errorf("nil entry should return IsPackaged=false")
	}
}

func TestServiceEntryEffectiveScope(t *testing.T) {
	if got := (&spec.ServiceEntry{}).EffectiveScope(); got != "system" {
		t.Errorf("default scope = %q, want system", got)
	}
	if got := (&spec.ServiceEntry{Scope: "user"}).EffectiveScope(); got != "user" {
		t.Errorf("explicit user scope = %q", got)
	}
}
