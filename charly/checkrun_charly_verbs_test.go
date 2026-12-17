package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/container"
	"github.com/opencharly/spec/spec"
)

// --- §F resolveLocalImageRef tests ---

// withLocalImages swaps container.ListLocalImages for the duration of the test.
// The resolution family lives in spec/container; container.ResolveLocalImageRef reads
// container's OWN ListLocalImages var (the kit re-export is a value-copy, not the var the body
// reads) — swap the one the callee reads.
func withLocalImages(t *testing.T, images []container.LocalImageInfo) {
	t.Helper()
	orig := container.ListLocalImages
	container.ListLocalImages = func(engine string) ([]container.LocalImageInfo, error) {
		return images, nil
	}
	t.Cleanup(func() { container.ListLocalImages = orig })
}

// withLocalImageExists swaps container.LocalImageExists for the duration of the test.
// container.ResolveLocalImageRef reads container's OWN LocalImageExists var —
// swap the one the callee reads.
func withLocalImageExists(t *testing.T, match func(engine, ref string) bool) {
	t.Helper()
	orig := container.LocalImageExists
	container.LocalImageExists = match
	t.Cleanup(func() { container.LocalImageExists = orig })
}

func TestResolveLocalImageRef_FullRefPresent(t *testing.T) {
	withLocalImageExists(t, func(engine, ref string) bool {
		return ref == "ghcr.io/opencharly/jupyter:latest"
	})
	got, err := container.ResolveLocalImageRef("podman", "ghcr.io/opencharly/jupyter:latest")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ghcr.io/opencharly/jupyter:latest" {
		t.Errorf("full ref should pass through; got %q", got)
	}
}

func TestResolveLocalImageRef_FullRefAbsent(t *testing.T) {
	withLocalImageExists(t, func(engine, ref string) bool { return false })
	_, err := container.ResolveLocalImageRef("podman", "ghcr.io/acme/missing:latest")
	if err == nil || !strings.Contains(err.Error(), "image not found in local storage") {
		t.Errorf("expected spec.ErrImageNotLocal, got: %v", err)
	}
}

func TestResolveLocalImageRef_ShortNameLabelMatch(t *testing.T) {
	withLocalImages(t, []container.LocalImageInfo{
		{
			Names:  []string{"ghcr.io/opencharly/jupyter:latest"},
			Labels: map[string]string{spec.LabelBox: "jupyter"},
		},
		{
			Names:  []string{"ghcr.io/opencharly/filebrowser:latest"},
			Labels: map[string]string{spec.LabelBox: "filebrowser"},
		},
	})
	got, err := container.ResolveLocalImageRef("podman", "jupyter")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ghcr.io/opencharly/jupyter:latest" {
		t.Errorf("label match should return full ref; got %q", got)
	}
}

func TestResolveLocalImageRef_ShortNameNameMatchFallback(t *testing.T) {
	// No charly label → falls back to repo-name trailing component match.
	withLocalImages(t, []container.LocalImageInfo{
		{Names: []string{"ghcr.io/someone-else/jupyter:latest"}},
	})
	got, err := container.ResolveLocalImageRef("podman", "jupyter")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ghcr.io/someone-else/jupyter:latest" {
		t.Errorf("name fallback should match trailing component; got %q", got)
	}
}

func TestResolveLocalImageRef_ShortNameLabelPreferredOverName(t *testing.T) {
	// Both a label-matched image AND a name-matched image exist; label wins.
	withLocalImages(t, []container.LocalImageInfo{
		{
			Names:  []string{"ghcr.io/someone-else/jupyter:latest"},
			Labels: map[string]string{}, // name-only
		},
		{
			Names:  []string{"ghcr.io/opencharly/jupyter:v2"},
			Labels: map[string]string{spec.LabelBox: "jupyter"},
		},
	})
	got, err := container.ResolveLocalImageRef("podman", "jupyter")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ghcr.io/opencharly/jupyter:v2" {
		t.Errorf("label-matched image should win; got %q", got)
	}
}

func TestResolveLocalImageRef_ShortNameAmbiguousError(t *testing.T) {
	withLocalImages(t, []container.LocalImageInfo{
		{Names: []string{"ghcr.io/one/jupyter:latest"}},
		{Names: []string{"ghcr.io/two/jupyter:latest"}},
	})
	_, err := container.ResolveLocalImageRef("podman", "jupyter")
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("expected ambiguous error, got: %v", err)
	}
}

func TestResolveLocalImageRef_ShortNameNoMatch(t *testing.T) {
	withLocalImages(t, []container.LocalImageInfo{
		{Names: []string{"ghcr.io/opencharly/jupyter:latest"}},
	})
	_, err := container.ResolveLocalImageRef("podman", "filebrowser")
	if err == nil || !strings.Contains(err.Error(), "image not found in local storage") {
		t.Errorf("expected spec.ErrImageNotLocal, got: %v", err)
	}
}

// Check names are the actual reserved verb key, not the retired generic
// "plugin" envelope. Exercise encoding and the compiled adapter dispatch;
// plugin-specific method behavior is tested in the owning candy.
func TestCheckKind_NewVerbsDispatched(t *testing.T) {
	cases := []struct {
		word  string
		input map[string]any
	}{
		{"cdp", map[string]any{"method": "status"}},
		{"wl", map[string]any{"method": "screenshot", "artifact": "/tmp/x"}},
		{"dbus", map[string]any{"method": "list"}},
		{"vnc", map[string]any{"method": "status"}},
		{"record", map[string]any{"method": "list"}},
		{"spice", map[string]any{"method": "status"}},
		{"libvirt", map[string]any{"method": "info"}},
	}
	for _, tc := range cases {
		t.Run(tc.word, func(t *testing.T) {
			const phase = "deployment"
			src := spec.Step{Check: "observe " + tc.word, Phase: phase, Verb: tc.word, Input: tc.input}
			wire, err := json.Marshal(src)
			if err != nil {
				t.Fatal(err)
			}
			var row map[string]json.RawMessage
			if err := json.Unmarshal(wire, &row); err != nil {
				t.Fatal(err)
			}
			if _, ok := row[tc.word]; !ok || row["plugin"] != nil || row["plugin_input"] != nil {
				t.Fatalf("check verb did not encode as one typed key: %s", wire)
			}
			var step spec.Step
			if err := json.Unmarshal(wire, &step); err != nil {
				t.Fatal(err)
			}

			exec := &fakeExecutor{}
			useCheckDispatchRegistry(t, kitVerbAdapter{kv: typedDispatchTestVerb{
				word: tc.word,
				run: func(cc spec.CheckContext, got *spec.Step) spec.CheckOutput {
					kind, err := got.StepKind()
					if got != &step || err != nil || kind != spec.KwCheck || got.Verb != tc.word ||
						got.CheckPhase() != phase || !reflect.DeepEqual(got.Input, tc.input) || cc.Exec() != exec {
						t.Fatalf("adapter lost check, verb input, phase, or host context: %+v", got)
					}
					return spec.CheckOutput{Stdout: "observation"}
				},
			}})
			r := hostVerbResolverFor(exec, spec.CheckModeLive)
			out, ok, err := r.RunVerb(context.Background(), &step)
			if err != nil || !ok || out.ExitStatus != 0 || out.Stdout != "observation" {
				t.Fatalf("dispatch = %+v, %t, %v", out, ok, err)
			}
		})
	}
}
