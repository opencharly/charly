package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"

	"testing"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// TestDnfConfigInherit verifies a child distro inherits the parent's Dnf when
// it declares none, and its own Dnf wins when set — same per-field merge as
// the other DistroDef sub-blocks (BaseUser, Pacstrap, …).
func TestDnfConfigInherit(t *testing.T) {
	dc := &spec.DistroConfig{Distro: map[string]*spec.ResolvedDistro{
		"fedora": {
			Bootstrap: spec.Bootstrap{InstallCmd: "dnf install -y"},
			Dnf:       &spec.Dnf{MaxParallelDownloads: 10, Fastestmirror: true},
		},
		"fedora-child":  {Inherits: "fedora"},                                          // no own Dnf → inherits
		"fedora-child2": {Inherits: "fedora", Dnf: &spec.Dnf{MaxParallelDownloads: 3}}, // own Dnf wins
	}}

	got := dc.ResolveDistro([]string{"fedora-child"})
	if got == nil || got.Dnf == nil {
		t.Fatal("expected inherited Dnf on child")
	}
	if got.Dnf.MaxParallelDownloads != 10 || !got.Dnf.Fastestmirror {
		t.Errorf("inherited Dnf = %+v, want {10 true}", *got.Dnf)
	}

	got2 := dc.ResolveDistro([]string{"fedora-child2"})
	if got2 == nil || got2.Dnf == nil || got2.Dnf.MaxParallelDownloads != 3 {
		t.Errorf("child's own Dnf should win, got %+v", got2.Dnf)
	}
}

// TestFormatForDistroID proves the SINGLE distroIDToFormat table (consulted by
// FormatHint) maps OS-release IDs to package formats.
func TestFormatForDistroID(t *testing.T) {
	cases := map[string]string{
		"fedora": "rpm", "rhel": "rpm", "ubuntu": "deb", "debian": "deb",
		"arch": "pac", "cachyos": "pac", "endeavouros": "pac", "unknown-distro": "",
	}
	for id, want := range cases {
		if got := hostenv.FormatForDistroID(id); got != want {
			t.Errorf("formatForDistroID(%q) = %q, want %q", id, got, want)
		}
	}
	// FormatHint walks ID then ID_LIKE through the same table.
	hd := &hostenv.HostDistro{ID: "weird", IDLike: []string{"arch"}}
	if got := hd.FormatHint(); got != "pac" {
		t.Errorf("FormatHint via ID_LIKE = %q, want pac", got)
	}
}

// TestPacstrapBuilderTemplateFieldsExist proves every `.Distro.Pacstrap.X` interpolated
// anywhere in this repo's manifest is a real field on spec.Pacstrap.
//
// This guards a CLASS, not a string. Go templates resolve struct fields at RENDER time, so a
// reference to a field that no longer exists compiles, validates, passes every unit test —
// and then fails at `charly vm build <bootstrap-vm>`, a path no CI gate exercises:
//
//	template: bootstrap-script:2:9: executing "bootstrap-script"
//	at <.Distro.Pacstrap.KeyringInitCmd>: can't evaluate field KeyringInitCmd
//	in type *spec.Pacstrap
//
// That is exactly what happened. charly#484 dropped the dead `keyring_init_cmd` field and its
// authored values, correctly verifying it had zero *Go* consumers — and missed this TEMPLATE
// consumer. Every pacstrap VM build in the repo was broken from that merge until the fix,
// arch and cachyos included, because the builder template is shared by all of them.
//
// Reflecting over the struct rather than listing allowed names is deliberate: a hand-kept list
// would have to be updated by the same person who forgot the template, which is no guard.
func TestPacstrapBuilderTemplateFieldsExist(t *testing.T) {
	manifest := filepath.Join(repoRootDir(t), "charly.yml")
	body, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatalf("reading %s: %v", manifest, err)
	}

	real := map[string]bool{}
	pt := reflect.TypeOf(spec.Pacstrap{})
	names := make([]string, 0, pt.NumField())
	for i := 0; i < pt.NumField(); i++ {
		real[pt.Field(i).Name] = true
		names = append(names, pt.Field(i).Name)
	}

	re := regexp.MustCompile(`\.Distro\.Pacstrap\.([A-Za-z0-9_]+)`)
	matches := re.FindAllSubmatch(body, -1)
	for _, m := range matches {
		field := string(m[1])
		if !real[field] {
			t.Errorf("charly.yml interpolates .Distro.Pacstrap.%s, which is NOT a field of "+
				"spec.Pacstrap. Every `charly vm build` of a bootstrap VM will fail at template "+
				"render, on a path no unit test reaches. spec.Pacstrap has: %v", field, names)
		}
	}
	t.Logf("checked %d .Distro.Pacstrap.* references against spec.Pacstrap %v", len(matches), names)
}
