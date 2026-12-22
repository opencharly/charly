package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCalVerOf(t *testing.T) {
	for version, want := range map[string]string{
		"v0.2026350.1002": "v2026.350.1002",
		"v0.2026351.418":  "v2026.351.0418",
		"v0.2026001.5":    "v2026.001.0005",
	} {
		if got, err := calVerOf(version); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", version, got, err, want)
		}
	}
	for _, version := range []string{"v0.2026351.1424-0.20261220093834-ec6f08928780", "v1.2.3", "main"} {
		if got, err := calVerOf(version); err == nil {
			t.Errorf("%s is no CalVer release, and was read as %s", version, got)
		}
	}
}

func TestCopyCarriedTakesDocumentsAndSchemasOnly(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "plugin")
	for _, name := range []string{"charly.yml", "main.go", "go.mod", "schema/a.cue", "cue.mod/module.cue", "candy/p/charly.yml", "testdata/charly.yml", ".github/x.cue"} {
		p := filepath.Join(from, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyCarried(from, to); err != nil {
		t.Fatal(err)
	}
	for name, carried := range map[string]bool{"charly.yml": true, "schema/a.cue": true, "cue.mod/module.cue": true, "candy/p/charly.yml": true, "main.go": false, "go.mod": false, "testdata/charly.yml": false, ".github/x.cue": false} {
		data, err := os.ReadFile(filepath.Join(to, name))
		if carried != (err == nil) || (carried && string(data) != name) {
			t.Errorf("%s: carried %v, want %v", name, err == nil, carried)
		}
	}
	if err := os.Remove(filepath.Join(from, "charly.yml")); err != nil {
		t.Fatal(err)
	}
	if err := copyCarried(from, filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a repository without its document was carried")
	}
}
