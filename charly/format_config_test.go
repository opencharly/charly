package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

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

func TestDnfConfigParse(t *testing.T) {
	var d spec.ResolvedDistro
	if err := yaml.Unmarshal([]byte("dnf:\n  max_parallel_downloads: 10\n  fastestmirror: true\n"), &d); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if d.Dnf == nil {
		t.Fatal("expected Dnf parsed")
	}
	if d.Dnf.MaxParallelDownloads != 10 || !d.Dnf.Fastestmirror {
		t.Errorf("Dnf = %+v, want {10 true}", *d.Dnf)
	}
}

// buildVocabulary reads the distros and builders of charly.yml. Each top-level node that carries one
// of the two keys is one of them.
func buildVocabulary(t *testing.T) (*spec.DistroConfig, map[string]*spec.Builder) {
	t.Helper()
	b, err := os.ReadFile("charly.yml")
	if err != nil {
		t.Fatal(err)
	}
	var nodes map[string]yaml.Node
	if err := yaml.Unmarshal(b, &nodes); err != nil {
		t.Fatal(err)
	}
	dc := &spec.DistroConfig{Distro: map[string]*spec.ResolvedDistro{}}
	builders := map[string]*spec.Builder{}
	for name, node := range nodes {
		var entry struct {
			Distro  *spec.ResolvedDistro `yaml:"distro"`
			Builder *spec.Builder        `yaml:"builder"`
		}
		if node.Kind != yaml.MappingNode {
			continue
		}
		if err := node.Decode(&entry); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if entry.Distro != nil {
			dc.Distro[name] = entry.Distro
		}
		if entry.Builder != nil {
			builders[name] = entry.Builder
		}
	}
	if len(dc.Distro) == 0 || len(builders) == 0 {
		t.Fatalf("charly.yml gives %d distros and %d builders", len(dc.Distro), len(builders))
	}
	return dc, builders
}

func TestAllFormatNames(t *testing.T) {
	dc, _ := buildVocabulary(t)
	names := dc.AllFormatNames()
	// aur is a builder, never a distro format.
	want := []string{"deb", "pac", "rpm"}
	if len(names) != len(want) {
		t.Errorf("expected %d format names, got %d: %v", len(want), len(names), names)
	}
	// Should be sorted
	for i := range want {
		if i >= len(names) || names[i] != want[i] {
			t.Errorf("format names not sorted or incomplete: got %v, want %v", names, want)
			break
		}
	}
}

func TestValidFormat(t *testing.T) {
	dc, _ := buildVocabulary(t)
	for _, name := range []string{"rpm", "deb", "pac"} {
		if !dc.ValidFormat(name) {
			t.Errorf("expected format %q to be valid", name)
		}
	}
	// aur is a build-time manager, not a box build format.
	if dc.ValidFormat("aur") {
		t.Error("aur is a valid build format")
	}
	// Negative control — an nFPM format the build vocabulary does NOT declare.
	// Without a rejected case this test could not tell ValidFormat from a
	// function that returns true for everything.
	if dc.ValidFormat("ipk") {
		t.Error("ipk should not be valid in default config (no distro declares it)")
	}
}

// TestDistroDefPrimaryFormat proves PrimaryFormat returns the distro's OS package format
// deterministically, and that the arch distro declares no `aur` format: aur is a
// builder, never a distro format.
func TestDistroDefPrimaryFormat(t *testing.T) {
	arch := &spec.ResolvedDistro{Format: map[string]*spec.Format{"pac": {}}}
	if got := arch.PrimaryFormat(); got != "pac" {
		t.Errorf("arch PrimaryFormat = %q, want pac", got)
	}
	fedora := &spec.ResolvedDistro{Format: map[string]*spec.Format{"rpm": {}}}
	if got := fedora.PrimaryFormat(); got != "rpm" {
		t.Errorf("fedora PrimaryFormat = %q, want rpm", got)
	}
	if got := (&spec.ResolvedDistro{Format: map[string]*spec.Format{}}).PrimaryFormat(); got != "" {
		t.Errorf("format-less PrimaryFormat = %q, want empty", got)
	}
	if cfg, _ := buildVocabulary(t); cfg.Distro["arch"] != nil && cfg.Distro["arch"].Format["aur"] != nil {
		t.Error("the arch distro declares an `aur` format: aur is a builder (builder.aur), not a distro format")
	}
	if got := (*spec.ResolvedDistro)(nil).PrimaryFormat(); got != "" {
		t.Errorf("nil PrimaryFormat = %q, want empty", got)
	}
}

// TestBuildersAuthorNoInstallBehaviour: each builder is there, and the aur host template guards
// its own output instead of swallowing a failure with `|| true`.
func TestBuildersAuthorNoInstallBehaviour(t *testing.T) {
	_, builders := buildVocabulary(t)
	for _, word := range []string{"aur", "npm", "pixi", "mise", "cargo"} {
		if builders[word] == nil {
			t.Fatalf("expected a %s builder definition", word)
		}
	}
	if strings.Contains(spec.BuilderPhaseTemplate(builders["aur"], spec.PhaseInstall, spec.VenueHostNative), "|| true") {
		t.Error("the aur host template swallows a failure with `|| true`")
	}
}

// TestBuilderNames: the builders that boxes use are named.
func TestBuilderNames(t *testing.T) {
	_, builders := buildVocabulary(t)
	names := (&spec.BuilderConfig{Builder: builders}).BuilderNames()
	for _, want := range []string{"pixi", "npm", "cargo", "aur"} {
		found := slices.Contains(names, want)
		if !found {
			t.Errorf("builder %q missing from %v", want, names)
		}
	}
}

// TestRpmHostCellHandlesRepos: on a host too, the rpm install writes the repository file, imports its key and
// enables the repository.
func TestRpmHostCellHandlesRepos(t *testing.T) {
	dc, _ := buildVocabulary(t)
	fd := dc.FindFormat("rpm")
	if fd == nil {
		t.Fatal("FindFormat(rpm) = nil")
	}
	tmpl := spec.FormatPhaseTemplate(fd, spec.PhaseInstall, spec.VenueHostNative)
	if tmpl == "" {
		t.Fatal("rpm format has no phase.install.host cell")
	}
	for _, want := range []string{
		"/etc/yum.repos.d/{{.name}}.repo",
		"rpm --import {{.gpgkey}}",
		"--enable-repo={{quote .name}}",
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("rpm host cell missing %q; got:\n%s", want, tmpl)
		}
	}
}

// TestPacHostCellHandlesRepos: on both venues, the pac install adds the repository and its key, from a file or
// a key server.
func TestPacHostCellHandlesRepos(t *testing.T) {
	dc, _ := buildVocabulary(t)
	fd := dc.FindFormat("pac")
	if fd == nil {
		t.Fatal("FindFormat(pac) = nil")
	}
	tmpl := spec.FormatPhaseTemplate(fd, spec.PhaseInstall, spec.VenueHostNative)
	if tmpl == "" {
		t.Fatal("pac format has no phase.install cell")
	}
	for _, want := range []string{
		"/etc/pacman.conf",
		"pacman-key --init",
		"pacman-key --recv-keys {{.key}}",
		"curl -fsSL {{quote .key}} -o /tmp/{{.name}}.gpg && pacman-key --add",
		"Server = {{.server}}",
		// The append is GUARDED: a second deploy on the same venue (a bed's
		// fresh-rebuild leg re-applies the plan, or a host that already carried
		// the repo) must not write a duplicate `[name]` section — pacman then
		// refuses every transaction with "could not register '<name>' database
		// (database already registered)".
		"grep -q '^\\[{{.name}}\\]' /etc/pacman.conf || printf",
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("pac install body missing %q; got:\n%s", want, tmpl)
		}
	}
	// The container venue must wrap the SAME body with the cacheMounts RUN prefix
	// (R3 — never a second copy).
	containerTmpl := spec.FormatPhaseTemplate(fd, spec.PhaseInstall, spec.VenueContainerBuilder)
	if !strings.Contains(containerTmpl, "RUN {{cacheMounts .CacheMounts}} \\\n") {
		t.Errorf("pac container venue missing the RUN cacheMounts wrapper; got:\n%s", containerTmpl)
	}
}

// TestDistroConfigFindFormat: each format has its host install and its uninstall template.
func TestDistroConfigFindFormat(t *testing.T) {
	dc, _ := buildVocabulary(t)
	for _, f := range []string{"rpm", "deb", "pac"} {
		fd := dc.FindFormat(f)
		if fd == nil {
			t.Errorf("FindFormat(%q) = nil, want a spec.Format", f)
			continue
		}
		if spec.FormatPhaseTemplate(fd, spec.PhaseInstall, spec.VenueHostNative) == "" {
			t.Errorf("format %q has no phase.install.host cell", f)
		}
		if fd.UninstallTemplate == "" {
			t.Errorf("format %q has no uninstall_template", f)
		}
	}
	if dc.FindFormat("nonexistent") != nil {
		t.Error("FindFormat(nonexistent) should be nil")
	}
}

// TestPacInstallUpgradeSemantics: the pac install upgrades (`-Syu`), because `-Sy` alone is a partial upgrade,
// and a local package installs with `-U`.
func TestPacInstallUpgradeSemantics(t *testing.T) {
	dc, _ := buildVocabulary(t)
	fd := dc.FindFormat("pac")
	if fd == nil {
		t.Fatal("FindFormat(pac) = nil")
	}
	tmpl := spec.FormatPhaseTemplate(fd, spec.PhaseInstall, spec.VenueHostNative)
	if !strings.Contains(tmpl, "pacman -Syu --noconfirm --needed") {
		t.Errorf("pac install body does not run `pacman -Syu --noconfirm --needed`; `-Sy` alone "+
			"is a partial upgrade. got:\n%s", tmpl)
	}
	if fd.LocalPkg == nil || fd.LocalPkg.InstallTemplate == "" {
		t.Fatal("pac format has no local_pkg.install_template")
	}
	if !strings.Contains(fd.LocalPkg.InstallTemplate, "pacman -U --noconfirm") {
		t.Errorf("pac local_pkg install must use `pacman -U`. got:\n%s", fd.LocalPkg.InstallTemplate)
	}

	// The body is continued with `&& \`, so a `#` line in it would cut the command short, and the build would
	// fail without a message.
	for _, body := range []struct{ name, text string }{
		{"install", tmpl},
		{"local_pkg.install", fd.LocalPkg.InstallTemplate},
	} {
		for _, line := range strings.Split(body.text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				t.Errorf("%s template emits a comment line into the shell body, which truncates a "+
					"`&& \\`-continued command: %q", body.name, strings.TrimSpace(line))
			}
		}
	}
}

// TestRunVenueBuilderStepRoutesHomeBuilders_LoaderShape: npm, pixi and cargo each have a host install, which is
// what sends them to the builder of home artifacts.
func TestRunVenueBuilderStepRoutesHomeBuilders_LoaderShape(t *testing.T) {
	_, bc := buildVocabulary(t)
	for _, b := range []string{"npm", "pixi", "cargo"} {
		def := bc[b]
		if def == nil {
			t.Fatalf("builder %q missing from charly.yml", b)
		}
		if def.Phases == nil || def.Phases.Install == nil || def.Phases.Install.Host == "" {
			t.Errorf("builder %q has no phase.install.host cell in charly.yml — the home-artifact routing decision has nothing to dispatch on", b)
		}
	}
}

// TestMiseBuilderVocabulary: a candy with a mise.toml or a .tool-versions gets the mise builder.
func TestMiseBuilderVocabulary(t *testing.T) {
	_, builders := buildVocabulary(t)
	b := builders["mise"]
	if b == nil {
		t.Fatal("charly.yml has no builder mise")
	}
	if !slices.Contains(b.DetectFiles, "mise.toml") || !slices.Contains(b.DetectFiles, ".tool-versions") {
		t.Fatalf("builder mise detect_file must include mise.toml + .tool-versions; got %v", b.DetectFiles)
	}
	if b.PathContributions == nil || !slices.Contains(b.PathContributions, "~/.local/share/mise/shims") {
		t.Fatalf("builder mise path_contribution must include the Home-based shims dir; got %v", b.PathContributions)
	}
	if b.InstallCommands == nil || b.InstallCommands["mise.toml"] != "mise install" {
		t.Fatalf("builder mise install_command must map mise.toml to mise install; got %v", b.InstallCommands)
	}
}
