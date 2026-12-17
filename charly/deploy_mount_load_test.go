package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestDeployMount_Loads proves the host charly LOADS a deploy node that authors the
// D-VOL-2 `mount:` map. The map is a field of spec.Deploy (`#Deploy.mount`,
// spec/schema/deploy.cue), and this test drives the loader path the deploy targets
// read: LoadUnified over a charly.yml carrying a pod node with a mount map, then the
// deploy node the host hands the deploy target.
func TestDeployMount_Loads(t *testing.T) {
	dir := t.TempDir()
	src := fedoraSourceNodes + `appbox:
    description: app image
    from: fedora-src
app:
    pod:
        from: appbox
        mount:
            db: {path: /var/lib/db}
            models: {path: /models, writable: false}
`
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(src), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	uf, ok, err := LoadUnified(dir)
	if err != nil {
		t.Fatalf("LoadUnified must load a deploy authoring `mount:`: %v", err)
	}
	if !ok || uf == nil {
		t.Fatal("LoadUnified returned no project")
	}
	dc := testProjectDeployConfig(uf)
	if dc == nil {
		t.Fatal("testProjectDeployConfig returned nil")
	}

	app, ok := dc.Deploy["app"]
	if !ok {
		t.Fatalf("deploy app not loaded; have %v", deployKeys(dc.Deploy))
	}
	if app.Mount == nil {
		t.Fatal("deploy app: authored `mount:` map did not survive the load")
	}
	if got := string(app.Mount["db"].Path); got != "/var/lib/db" {
		t.Errorf("mount db path = %q, want /var/lib/db", got)
	}
	if got := app.Mount["models"]; got.Writable == nil || *got.Writable {
		t.Errorf("mount models writable = %v, want &false", got.Writable)
	}
}
