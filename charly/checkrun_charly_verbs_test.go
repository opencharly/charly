package main

import (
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
