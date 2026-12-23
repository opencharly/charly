package main

// plugin_served_provenance_test.go — the LOUD-provenance contract for a plugin's SERVED
// artifact, plus the SHIPPED proof that the host-build arm really builds and serves the candy's
// own source (not a prebuilt binary).
//
// RCA this pins (RC3): two ~20-minute bed runs were discarded because the run log could not say
// which plugin binary served the verbs. The only line naming the plugin resolved a TAG
// ("Resolved @github.com/opencharly/plugin-kube -> v2026.251.0449 (latest tag)"), while the bytes
// that actually executed came from a different build; the served binary was identified only
// afterwards, by reading strings out of it. Each case below fails on the old behaviour.

import (
	"io"
	"os"

	"path/filepath"
	"strings"
	"testing"
)

// captureStderr runs fn with os.Stderr redirected to a pipe and returns everything written.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	if cerr := w.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	os.Stderr = old
	return <-done
}

// isolatePluginSearch makes the baked-plugin search path AND the plugin-build store OWNED by the
// test: $CHARLY_PLUGIN_DIR points at bakedDir (or an empty temp dir when the test needs NO baked
// hit), the FHS baked dir is off the search because the running binary is faked to a dev/worktree
// path (packagedInstall() == false — issue #328), and the build cache is rooted at a temp
// CHARLY_CACHE_DIR.
//
// BOTH cache roots are set deliberately: the phase-1 cutover moved the plugin binary build onto the
// sdk store, whose cache root is $XDG_CACHE_HOME/charly, relocated by its own overrides
// ($CHARLY_CACHE_HOME, or $CHARLY_CACHE_DIR) through the ONE resolver
// (`spec/storeroot.CacheDir`, re-exported as `storekit.CacheDir`) —
// XDG_CACHE_HOME alone would no longer contain it. XDG_RUNTIME_DIR is not
// pinned here, so the store's per-key build lock lands under the state root; HOME is redirected with
// the rest so a test never writes into the user's real roots.
//
// Moving XDG_CACHE_HOME also moves Go's own build cache, which would start every host-build
// cold; TestMain pins GOCACHE to the real cache before any test runs, so these builds reuse the
// compiled sdk packages.
func isolatePluginSearch(t *testing.T, bakedDir string) {
	t.Helper()
	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("CHARLY_CACHE_DIR", filepath.Join(cacheHome, "charly"))
	if bakedDir == "" {
		bakedDir = t.TempDir()
	}
	t.Setenv("CHARLY_PLUGIN_DIR", bakedDir)
	savedExe := packagedInstallExe
	packagedInstallExe = filepath.Join(t.TempDir(), "charly")
	t.Cleanup(func() { packagedInstallExe = savedExe })
}

func TestPluginArtifactID_ContentAddressBeatsMtime(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "plugin-h4")
	if err := os.WriteFile(bin, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := pluginArtifactID(bin, ""); !strings.Contains(got, "mtime") {
		t.Fatalf("a binary with no store entry must identify by size+mtime, got %q", got)
	}
	// The content address (what a host-built plugin gets, and what the store addresses its payload
	// blob by) outranks mtime.
	digest := contentDigestOf(bin)
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
		t.Fatalf("contentDigestOf must render the store's sha256 content address, got %q", digest)
	}
	if got := pluginArtifactID(bin, digest); got != digest {
		t.Fatalf("pluginArtifactID with a content address = %q, want %q", got, digest)
	}
	// The digest is the CONTENT's, not the path's: identical bytes under a different name agree,
	// different bytes do not.
	other := filepath.Join(t.TempDir(), "plugin-h4-copy")
	if err := os.WriteFile(other, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if contentDigestOf(other) != digest {
		t.Fatalf("identical bytes must render one content address, got %q vs %q", contentDigestOf(other), digest)
	}
	if err := os.WriteFile(other, []byte("different"), 0o755); err != nil {
		t.Fatal(err)
	}
	if contentDigestOf(other) == digest {
		t.Fatal("different bytes rendered the SAME content address")
	}
	if got := contentDigestOf(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Fatalf("an unreadable binary must render no content address, got %q", got)
	}
	if got := pluginArtifactID(filepath.Join(t.TempDir(), "missing"), ""); got != "" {
		t.Fatalf("an unreadable binary must identify as empty, got %q", got)
	}
}

// TestPluginServedLine_DistinguishesEveryServedArtifact is the defect itself: a host-built
// plugin and a baked one must NOT render the same provenance line.
func TestPluginServedLine_DistinguishesEveryServedArtifact(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "plugin-h4")
	if err := os.WriteFile(bin, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	const ref = "plugin-h4"

	built := pluginServedLine(ref, "/src/plugin-h4", bin, "", false)
	// The identity is the CONTENT ADDRESS now (the .stamp sidecar is deleted with this cutover),
	// so the line names a string the store can be asked about.
	for _, want := range []string{"plugin " + ref + ":", "served from " + bin, "build " + contentDigestOf(bin), "source /src/plugin-h4"} {
		if !strings.Contains(built, want) {
			t.Errorf("built-plugin line %q is missing %q", built, want)
		}
	}

	baked := pluginServedLine(ref, "", bin, "", true)
	if !strings.Contains(baked, "served from baked binary "+bin) || !strings.Contains(baked, "build sha256:") {
		t.Errorf("baked-plugin line = %q, want the baked binary path + a build id", baked)
	}

	if built == baked {
		t.Errorf("a host-built plugin and a baked one render the SAME provenance line: %q", built)
	}

	// The override arm (charly #587's named follow-up wave): it must name the OVERRIDE ROOT — not
	// just the source dir — and stay distinguishable from BOTH other arms.
	overridden := pluginServedLine(ref, "/src/plugin-h4", bin, "/src/override-root", false)
	if want := "plugin " + ref + ": using LOCAL OVERRIDE /src/override-root — serving " + bin; !strings.Contains(overridden, want) {
		t.Errorf("override line %q is missing %q", overridden, want)
	}
	if !strings.Contains(overridden, "source /src/plugin-h4") {
		t.Errorf("the override arm must still name the tree that served the build: %q", overridden)
	}
	if overridden == built || overridden == baked {
		t.Errorf("the override arm must not render the same line as the baked/built arms: %q", overridden)
	}
}

func TestReportPluginServed_WritesTheProvenanceLine(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "plugin-h4")
	if err := os.WriteFile(bin, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	isolatePluginSearch(t, "")
	got := captureStderr(t, func() { reportPluginServed("plugin-h4", "/src/plugin-h4", bin, "") })
	if !strings.Contains(got, "plugin plugin-h4: served from "+bin) {
		t.Fatalf("reportPluginServed did not print the provenance line; stderr:\n%s", got)
	}
	if !strings.Contains(got, "source /src/plugin-h4") {
		t.Fatalf("the provenance line must name the SOURCE tree that served the build; stderr:\n%s", got)
	}
}
