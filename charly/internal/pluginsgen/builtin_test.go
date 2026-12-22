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
		"v0.2026351.1425-0.20261220093834-ec6f08928780": "",
		"v0.0.0-20261220093834-ec6f08928780":            "",
	} {
		if got, err := calVerOf(version); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", version, got, err, want)
		}
	}
	for _, version := range []string{"v1.2.3", "main", "v0.2026351.1424-rc1"} {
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

func TestModuleVersionReadsAPinInEveryForm(t *testing.T) {
	gomod := filepath.Join(t.TempDir(), "go.mod")
	if err := os.WriteFile(gomod, []byte("module x\n\nrequire example.com/one v1.0.0\n\nrequire (\n\texample.com/two v2.0.0 // indirect\n\texample.com/twofold v3.0.0\n)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for module, want := range map[string]string{"example.com/one": "v1.0.0", "example.com/two": "v2.0.0", "example.com/twofold": "v3.0.0", "example.com/tw": ""} {
		if got, err := moduleVersion(gomod, module); got != want || (err != nil) != (want == "") {
			t.Errorf("%s: %q, %v, want %q", module, got, err, want)
		}
	}
}
