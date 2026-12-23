package main

import (
	"reflect"
	"testing"
)

// TestMergeDefaultStep_ByShape pins D-DEF-3's merge: maps per key, lists of named entries per
// name, any other value replaced, an explicit null clearing (D-DEF-5).
func TestMergeDefaultStep_ByShape(t *testing.T) {
	base := map[string]any{
		"image_registry": "ghcr.io/project",
		"update_gate":    "project-gate",
		"publish":        map[string]any{"web": map[string]any{"port": 80}, "api": map[string]any{"port": 81}},
		"list":           []any{map[string]any{"name": "a", "v": 1}, map[string]any{"name": "b", "v": 2}},
		"plain":          []any{"x", "y"},
	}
	over := map[string]any{
		"image_registry": "registry.local:5000",
		"update_gate":    nil,
		"publish":        map[string]any{"web": map[string]any{"port": 8080}},
		"list":           []any{map[string]any{"name": "b", "v": 20}, map[string]any{"name": "c", "v": 3}},
		"plain":          []any{"z"},
	}
	got := mergeDefaultStep(base, over)
	want := map[string]any{
		"image_registry": "registry.local:5000",
		"publish":        map[string]any{"web": map[string]any{"port": 8080}, "api": map[string]any{"port": 81}},
		"list":           []any{map[string]any{"name": "a", "v": 1}, map[string]any{"name": "b", "v": 20}, map[string]any{"name": "c", "v": 3}},
		"plain":          []any{"z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeDefaultStep =\n%#v\nwant\n%#v", got, want)
	}
	if mergeDefaultStep(nil, nil) != nil {
		t.Fatal("two absent steps must merge to absent")
	}
}
