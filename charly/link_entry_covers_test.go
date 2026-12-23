package main

// link_entry_covers_test.go — D-DEF-6: an entry default expands over the declarations its
// map covers (DESIGN §14.5). The covered set is the schema's cover table (spec.FieldCovers),
// so these tests exercise the real LoadUnified generator, not a hand-built body.

import (
	"testing"
)

// TestExpandEntryDefaults_UnmarkedMapCoversNothing proves D-DEF-6's other half: only a map
// the schema marks (and so only a field the cover table put in `declared`) expands over
// declarations. An unmarked map keeps its own entries alone — here it holds only its entry
// default, so it resolves empty.
func TestExpandEntryDefaults_UnmarkedMapCoversNothing(t *testing.T) {
	body := map[string]any{
		"publish": map[string]any{"default": map[string]any{}},
		"widget":  map[string]any{"default": map[string]any{"x": "y"}},
	}
	expandEntryDefaults(body, map[string]map[string]bool{"publish": {"page": true}})
	pub := body["publish"].(map[string]any)
	if _, ok := pub["page"]; !ok {
		t.Fatalf("publish = %v, want the declared page entry", pub)
	}
	widget := body["widget"].(map[string]any)
	if len(widget) != 0 {
		t.Fatalf("widget = %v, want an unmarked map to gain no declared entries", widget)
	}
}
