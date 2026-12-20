package main

// packaging_test.go — the charly candy's `packaging:` section
// (packaging/charly.yml) is the single source of truth for native-package
// metadata: `charly release-package` (sdk/packagekit) reads ONLY it, and the
// per-distro package repos pass it to the plugin as --candy. There are no pkg/*
// PKGBUILD/spec/control files; this file asserts (a) the section parses into the
// spec.Packaging type with every entry a plain package name, (b) the variant
// plugin sets are exactly the welded plugins the release workflow publishes
// (12, incl. plugin-review + plugin-pipeline), and (c) the systemd: unit
// section the package ships (the systemd-started charly MCP server's units) while
// asserting the retired config: section is NOT reintroduced — spec#183 dropped the
// system-wide /etc/charly/charly.yml project from the package config).

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

const (
	candyCharlyYML = "../packaging/charly.yml"
	// charly-dev is declared in the PROJECT manifest, not a candy dir: its
	// `copy: bin/charly` must resolve against the repo root, and a candy takes its
	// declaring file's directory as SourceDir.
	rootCharlyYML = "../charly.yml"
	hostPlugins   = "../scripts/host-command-plugins.txt"
)

var plainName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9+._-]*$`)

// loadPackaging parses the `packaging:` section from the charly candy.
func loadPackaging(t *testing.T) *spec.Packaging {
	t.Helper()
	data, err := os.ReadFile(candyCharlyYML)
	if err != nil {
		t.Fatalf("read %s: %v", candyCharlyYML, err)
	}
	var doc struct {
		Charly struct {
			Candy struct {
				Packaging *spec.Packaging `yaml:"packaging"`
			} `yaml:"candy"`
		} `yaml:"charly"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", candyCharlyYML, err)
	}
	if doc.Charly.Candy.Packaging == nil {
		t.Fatalf("%s has no packaging: section", candyCharlyYML)
	}
	return doc.Charly.Candy.Packaging
}

// TestPackagingSectionWellFormed — the section parses into spec.Packaging, carries
// the common fields, and every dep/optdep/suggest/variant-plugin entry is a plain
// package name (no version operators, spaces, or commas).
func TestPackagingSectionWellFormed(t *testing.T) {
	pkg := loadPackaging(t)

	if pkg.Name != "charly" {
		t.Errorf("packaging.name = %q, want %q", pkg.Name, "charly")
	}
	if pkg.Description == "" {
		t.Error("packaging.description is empty")
	}
	if pkg.Maintainer == "" {
		t.Error("packaging.maintainer is empty")
	}

	for tag, names := range pkg.Depend {
		checkPlainNames(t, "depend."+tag, names...)
	}
	for fname, f := range pkg.Formats {
		checkPlainNames(t, fname+".recommends", f.Recommends...)
		checkPlainNames(t, fname+".suggests", f.Suggests...)
		checkPlainNames(t, fname+".optdepends", optdepNames(f)...)
	}

	for vname, v := range pkg.Variant {
		if v.Description == "" {
			t.Errorf("variant %q has an empty description", vname)
		}
		checkPlainNames(t, "variant "+vname+" plugin", v.Plugin...)
		checkPlainNames(t, "variant "+vname+" depend", v.Depend...)
	}
	// D-CANDY-6: the variant keyed by the packaging name is the plain package.
	if pkg.Variant[pkg.Name] == nil {
		t.Errorf("no variant keyed by the packaging name %q (the plain package)", pkg.Name)
	}
}

// TestPackagingFormatsAreTheBuiltOnes — the formats: map names exactly the formats
// sdk/packagekit builds (archlinux, deb, rpm) plus the deferred msix entry: an entry
// for any other format is metadata nothing builds.
func TestPackagingFormatsAreTheBuiltOnes(t *testing.T) {
	pkg := loadPackaging(t)
	got := slices.Sorted(maps.Keys(pkg.Formats))
	if want := []string{"archlinux", "deb", "msix", "rpm"}; !slices.Equal(got, want) {
		t.Errorf("packaging.formats = %v, want exactly %v", got, want)
	}
}

// TestPackagingDependsAreTheBuiltOnes — the depend: map names exactly the charly
// package formats the built nFPM formats install with (pac for archlinux, deb, rpm):
// a depend list for any other format is a dependency set nothing installs.
func TestPackagingDependsAreTheBuiltOnes(t *testing.T) {
	pkg := loadPackaging(t)
	got := slices.Sorted(maps.Keys(pkg.Depend))
	if want := []string{"deb", "pac", "rpm"}; !slices.Equal(got, want) {
		t.Errorf("packaging.depend = %v, want exactly %v", got, want)
	}
}

// TestPackagingDeclaresTheContainerdEngineStack — the containerd engine stack
// (the nerdctl CLI, CNI plugins, rootlesskit and buildkit) is a hard dependency
// on the distro that HAS a nerdctl package (archlinux; cachyos inherits it), and
// NOT on rpm/deb where no such package exists.
func TestPackagingDeclaresTheContainerdEngineStack(t *testing.T) {
	pkg := loadPackaging(t)
	stack := []string{"nerdctl", "cni-plugins", "rootlesskit", "buildkit"}
	for _, tag := range []string{"pac"} {
		names, ok := pkg.Depend[tag]
		if !ok {
			t.Fatalf("depend.%s missing", tag)
		}
		for _, p := range stack {
			if !slices.Contains(names, p) {
				t.Errorf("depend.%s must include %q (the containerd engine stack)", tag, p)
			}
		}
	}
	for _, tag := range []string{"rpm", "deb"} {
		names, ok := pkg.Depend[tag]
		if !ok {
			t.Fatalf("depend.%s missing — the negative assertion must not silently vanish", tag)
		}
		for _, p := range stack {
			if slices.Contains(names, p) {
				t.Errorf("depend.%s must NOT include %q — no such package exists", tag, p)
			}
		}
	}
}

// TestPackagingDeclaresTheKindClusterTool — the kind (Kubernetes-in-Docker) tool
// is a hard dependency on archlinux (where the `kind` package exists in extra) +
// its containerd engine prerequisite, and a `suggest` on rpm/deb where
// no native package exists (kind-integration: the `kindcluster` deploy substrate).
func TestPackagingDeclaresTheKindClusterTool(t *testing.T) {
	pkg := loadPackaging(t)

	for _, p := range []string{"kind", "containerd"} {
		if !slices.Contains(pkg.Depend["pac"], p) {
			t.Errorf("depend.pac must include %q (the kindcluster substrate tool)", p)
		}
	}
	// rpm/deb are both the nFPM format names (formats) and the charly package
	// formats (depend), so one word indexes both maps here.
	// The distros with no native kind package SUGGEST it (not depend — it is
	// optional tooling; the layer-kind candy downloads the pinned binary there).
	for _, distro := range []string{"rpm", "deb"} {
		f, ok := pkg.Formats[distro]
		if !ok {
			t.Fatalf("format %q missing", distro)
		}
		if !slices.Contains(f.Suggests, "kind") {
			t.Errorf("%s.suggests must include %q (the kindcluster substrate tool)", distro, "kind")
		}
		if slices.Contains(pkg.Depend[distro], "kind") {
			t.Errorf("%s: depend must NOT include %q — no native package exists there", distro, "kind")
		}
	}
}

// TestPackagingDeclaresTheVirtctlClient — virtctl (the KubeVirt client) is a host
// runtime dependency of the `kubevirt:` deploy substrate's HOST-side guest-ssh
// `virtctl port-forward` (the managed alias `prepare-venue` publishes; RCA
// plugin-kubevirt#11). Arch ships it AUR-only (`virtctl-bin` → optdepend, like
// cloudflared-bin), so rpm/deb SUGGEST it — the same convention as `kind`
// (no native package in the Fedora/Debian repos).
func TestPackagingDeclaresTheVirtctlClient(t *testing.T) {
	pkg := loadPackaging(t)

	if _, ok := pkg.Formats["archlinux"].OptDepends["virtctl-bin"]; !ok {
		t.Errorf("archlinux.optdepends must include %q (AUR-only virtctl client)", "virtctl-bin")
	}
	for _, distro := range []string{"rpm", "deb"} {
		f, ok := pkg.Formats[distro]
		if !ok {
			t.Fatalf("format %q missing", distro)
		}
		if !slices.Contains(f.Suggests, "virtctl") {
			t.Errorf("%s.suggests must include %q (the KubeVirt client)", distro, "virtctl")
		}
		if slices.Contains(pkg.Depend[distro], "virtctl") {
			t.Errorf("%s: depend must NOT include %q — it is not a hard native dep", distro, "virtctl")
		}
	}
}

func checkPlainNames(t *testing.T, what string, names ...string) {
	t.Helper()
	for _, n := range names {
		if !plainName.MatchString(n) {
			t.Errorf("%s: %q is not a plain package name", what, n)
		}
	}
}

// TestPackagingVariantsCoverWeldedPlugins — every variant plugin must be one of
// the welded plugins the release workflow publishes, and the union of all
// variant plugin sets must cover every one of them. A variant naming a plugin
// absent from the release tarball fails loudly at package-build time (the plugin
// validates the variant's list against the --plugins dir); this test catches the
// drift at the source.
func TestPackagingVariantsCoverWeldedPlugins(t *testing.T) {
	pkg := loadPackaging(t)

	welded := readWeldedPlugins(t)
	union := map[string]bool{}
	for _, v := range pkg.Variant {
		for _, p := range v.Plugin {
			union[p] = true
			if !welded[p] {
				t.Errorf("variant plugin %q is not in scripts/host-command-plugins.txt", p)
			}
		}
	}
	for w := range welded {
		if !union[w] {
			t.Errorf("welded plugin %q appears in no packaging variant", w)
		}
	}
}

// TestPackagingFullVariantIsComplete — the `full` variant is described as the
// complete welded set ("All twelve welded command plugins"), so it must carry
// every plugin the release publishes. The union check above is satisfied as long
// as SOME variant names each plugin, so it did not catch plugin-pipeline being
// added to `default` but omitted from `full`; this asserts the completeness of
// the variant that claims it.
func TestPackagingFullVariantIsComplete(t *testing.T) {
	pkg := loadPackaging(t)

	full, ok := pkg.Variant["full"]
	if !ok {
		t.Fatal("no `full` variant")
	}
	have := map[string]bool{}
	for _, p := range full.Plugin {
		have[p] = true
	}
	for w := range readWeldedPlugins(t) {
		if !have[w] {
			t.Errorf("full variant is missing welded plugin %q", w)
		}
	}
}

// TestPackagingSystemdDeclarations — the packaging.systemd section ships two
// non-autostarting charly-mcp units (system + user scope), both binding the MCP
// server to loopback only on the HOST (P3 — --listen 127.0.0.1:18765; a
// pod/VM deployment overrides with --listen 0.0.0.0:18765) and both running
// from the shipped system project (/etc/charly). sdk/packagekit renders them to
// /usr/lib/systemd/{system,user}/<name>.service; the per-distro install tests
// assert the units exist and are disabled (the non-autostarting contract — the
// user starts on demand with systemctl start / systemctl --user start).
func TestPackagingSystemdDeclarations(t *testing.T) {
	pkg := loadPackaging(t)
	if len(pkg.Systemd) != 2 {
		t.Fatalf("packaging.systemd has %d unit(s), want 2 (system + user charly-mcp)", len(pkg.Systemd))
	}
	byScope := map[string]*spec.PackagingSystemdUnit{}
	for _, u := range pkg.Systemd {
		if u.Name != "charly-mcp" {
			t.Errorf("unit name = %q, want %q", u.Name, "charly-mcp")
		}
		if !strings.Contains(u.Exec, "127.0.0.1:18765") {
			t.Errorf("unit %q exec %q does not bind 127.0.0.1:18765 (the host loopback default)", u.Scope, u.Exec)
		}
		if u.Restart != "on-failure" {
			t.Errorf("unit %q restart = %q, want on-failure (an on-demand unit: a clean stop stays stopped)", u.Scope, u.Restart)
		}
		if u.Working_directory != "/etc/charly" {
			t.Errorf("unit %q working_directory = %q, want /etc/charly (the shipped system project)", u.Scope, u.Working_directory)
		}
		byScope[u.Scope] = u
	}
	if byScope["system"] == nil {
		t.Error("no system-scope unit (rendered to /usr/lib/systemd/system/charly-mcp.service)")
	}
	if byScope["user"] == nil {
		t.Error("no user-scope unit (rendered to /usr/lib/systemd/user/charly-mcp.service)")
	}
	sys := byScope["system"]
	if len(sys.After) == 0 || !slices.Contains(sys.After, "network-online.target") {
		t.Errorf("system unit after = %v, want network-online.target", sys.After)
	}
	if len(sys.Wants) == 0 || !slices.Contains(sys.Wants, "network-online.target") {
		t.Errorf("system unit wants = %v, want network-online.target", sys.Wants)
	}
}

// TestPackagingDropsSystemProject — there is no #PackagingConfig (no packaging.config
// section), so the system project is dropped from the package config:
// /etc/charly/charly.yml stays a
// READ location only (loaderkit.DefaultSystemConfigPath), with NO package
// artifact. This test is the witness of the DROP and fails if the deletion is
// reverted on EITHER the field or a plan run-step. (It replaces the deleted
// TestPackagingConfigDeclared; the behavioural drop itself lives in the sdk
// bump — sdk v0.2026272.1813 deleted packagekit/config.go's pkg.Config render.)
func TestPackagingDropsSystemProject(t *testing.T) {
	data, err := os.ReadFile(candyCharlyYML)
	if err != nil {
		t.Fatalf("read %s: %v", candyCharlyYML, err)
	}
	// Parse generically: a reverted deletion must fail on EITHER surface — a
	// re-declared `packaging.config:` field OR a plan run-step that re-ships the
	// file. A typed struct would not see the removed field, so use the raw tree.
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", candyCharlyYML, err)
	}
	body, _ := doc["charly"].(map[string]any)["candy"].(map[string]any)
	if body == nil {
		t.Fatalf("%s: missing charly.candy body", candyCharlyYML)
	}
	if pkg, ok := body["packaging"].(map[string]any); ok {
		if _, declared := pkg["config"]; declared {
			t.Error("packaging.config is declared; spec#183 dropped it — the package must NOT ship /etc/charly/charly.yml")
		}
	}
	if plan, ok := body["plan"].([]any); ok {
		for _, st := range plan {
			sm, _ := st.(map[string]any)
			cmd, _ := sm["command"].(string)
			if strings.Contains(cmd, "/etc/charly/charly.yml") {
				t.Errorf("packaging plan step %v ships /etc/charly/charly.yml; spec#183 dropped the system project from the package config (the path is a read location only)", sm["run"])
			}
		}
	}
}

// optdepNames returns the sorted keys of a format's optdepends map.
func optdepNames(f *spec.PackagingFormat) []string {
	if f == nil {
		return nil
	}
	out := make([]string, 0, len(f.OptDepends))
	for k := range f.OptDepends {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// readWeldedPlugins returns the set of plugin names in
// scripts/host-command-plugins.txt (the welded command plugins the release workflow
// publishes).
func readWeldedPlugins(t *testing.T) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(hostPlugins)
	if err != nil {
		t.Fatalf("read %s: %v", hostPlugins, err)
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Entries are `<name>@<tag>`: the release workflow clones each welded plugin's
		// own repo at that pin. A bare name is a malformed entry, not a legacy form —
		// the workflow rejects it too, so accepting it here would let the test pass on
		// a list the release cannot build.
		name, ref, ok := strings.Cut(line, "@")
		if !ok || name == "" || ref == "" {
			t.Errorf("%s: %q is not `<name>@<tag>`", hostPlugins, line)
			continue
		}
		out[name] = true
	}
	return out
}

// TestDistroRepoInstallDeclared — the charly candy's `distro:` section must
// declare the charly package + a signed repo entry for every distro the
// release workflow publishes (debian, ubuntu, fedora, arch). The
// distro repo install is the canonical binary source for box compositions
// (there is no baked `copy: bin/charly` step); a box composing the candy without these entries would have no
// charly binary. Fails without the distro-repo change.
func TestDistroRepoInstallDeclared(t *testing.T) {
	data, err := os.ReadFile(candyCharlyYML)
	if err != nil {
		t.Fatalf("read %s: %v", candyCharlyYML, err)
	}
	var doc struct {
		Charly struct {
			Candy struct {
				Distro map[string]struct {
					Package []string         `yaml:"package"`
					Repo    []map[string]any `yaml:"repo"`
				} `yaml:"distro"`
			} `yaml:"candy"`
		} `yaml:"charly"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", candyCharlyYML, err)
	}
	distros := doc.Charly.Candy.Distro
	// Exactly the published repos: a distro entry with no published repo behind it
	// installs from a dead URL.
	got := slices.Sorted(maps.Keys(distros))
	if want := []string{"arch", "debian", "fedora", "ubuntu"}; !slices.Equal(got, want) {
		t.Errorf("distro: entries = %v, want exactly the published repos %v", got, want)
	}
	for _, d := range []string{"debian", "ubuntu", "fedora", "arch"} {
		cfg, ok := distros[d]
		if !ok {
			t.Errorf("distro %q: no distro: section entry", d)
			continue
		}
		if !slices.Contains(cfg.Package, "charly") {
			t.Errorf("distro %q: package: list %v does not include %q", d, cfg.Package, "charly")
		}
		if len(cfg.Repo) == 0 {
			t.Errorf("distro %q: no repo: entry (the charly binary has no install source)", d)
		}
	}
}

// TestCharlyDevCandyDeclared — the candy split contract: `charly` installs from the
// published per-distro package repos (no copy step), and `charly-dev` is the
// local-source install for charly check beds ONLY (the sole surviving `copy:
// bin/charly` step, resolved relative to the REPO ROOT — charly-dev is declared in
// charly.yml, and a candy's SourceDir is its declaring file's dir). A regress here (e.g.
// the copy step leaking back into `charly`, or charly-dev losing its copy step)
// would silently reintroduce the stale-binary install that broke every
// remote-fetched `charly` candy (bin/charly is gitignored).
func TestCharlyDevCandyDeclared(t *testing.T) {
	dev, err := os.ReadFile(rootCharlyYML)
	if err != nil {
		t.Fatalf("read %s: %v", rootCharlyYML, err)
	}
	devDoc := struct {
		CharlyDev struct {
			Candy struct {
				Version string `yaml:"version"`
				Plan    []struct {
					Run  string `yaml:"run"`
					Copy string `yaml:"copy"`
					To   string `yaml:"to"`
				} `yaml:"plan"`
			} `yaml:"candy"`
		} `yaml:"charly-dev"`
	}{}
	if err := yaml.Unmarshal(dev, &devDoc); err != nil {
		t.Fatalf("parse %s: %v", rootCharlyYML, err)
	}
	devC := devDoc.CharlyDev.Candy
	foundCopy := false
	for _, step := range devC.Plan {
		if step.Run == "copy=bin/charly" && step.Copy == "bin/charly" && step.To == "/usr/bin/charly" {
			foundCopy = true
		}
	}
	if !foundCopy {
		t.Errorf("charly-dev: plan has no `run: copy=bin/charly` / `copy: bin/charly` / `to: /usr/bin/charly` step")
	}

	// The `charly` candy must NOT carry the copy step — its binary comes from the
	// published package repos (TestDistroRepoInstallDeclared asserts those exist).
	mainData, err := os.ReadFile(candyCharlyYML)
	if err != nil {
		t.Fatalf("read %s: %v", candyCharlyYML, err)
	}
	mainDoc := struct {
		Charly struct {
			Candy struct {
				Plan []struct {
					Run  string `yaml:"run"`
					Copy string `yaml:"copy"`
				} `yaml:"plan"`
			} `yaml:"candy"`
		} `yaml:"charly"`
	}{}
	if err := yaml.Unmarshal(mainData, &mainDoc); err != nil {
		t.Fatalf("parse %s: %v", candyCharlyYML, err)
	}
	for _, step := range mainDoc.Charly.Candy.Plan {
		if step.Copy != "" {
			t.Errorf("charly: plan must not carry a copy step (the package install is the binary source); found copy=%q", step.Copy)
		}
	}
}

// TestInlineCandySourceDirIsProjectRoot pins the rule that lets charly-dev live in
// charly.yml instead of a candy/ directory: a candy declared INLINE in the project
// manifest takes the manifest's own directory as its SourceDir
// (loader_threaded.go:395), so a relative `copy:` path resolves against the repo root.
//
// This is not a style detail. charly-dev's `copy: bin/charly` is the sole surviving
// local-source install, and repo-root bin/charly is where `scripts/bootstrap-charly.sh` writes
// the binary. If inline candies ever anchored somewhere else, that copy would silently
// read the wrong path — or nothing — and every check bed welding charly-dev would
// install a stale or absent binary while still validating. The former
// candy/charly-dev/bin/charly copy existed ONLY to satisfy a candy-dir-relative
// resolution; this test is what makes deleting it safe.
func TestInlineCandySourceDirIsProjectRoot(t *testing.T) {
	root := t.TempDir()
	manifest := "inline-copy-candy:\n" +
		"    description: Inline candy carrying a relative copy path, the charly-dev shape.\n" +
		"    file:\n" +
		"        /usr/bin/charly:\n" +
		"            copy: bin/charly\n" +
		"            mode: \"0755\"\n"
	if err := os.WriteFile(filepath.Join(root, spec.UnifiedFileName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	uf, ok, err := LoadUnified(root)
	if err != nil || !ok || uf == nil {
		t.Fatalf("LoadUnified(%s): ok=%v err=%v", root, ok, err)
	}
	scanned, scanErr := projectLoad{dir: root, uf: uf, present: ok}.scanCandies(uf.ProjectConfig(), spec.ResolveOpts{})
	if scanErr != nil {
		t.Fatalf("scan failed: %v", scanErr)
	}
	dirs := candyDirsFromScan(scanned)

	src, found := dirs["inline-copy-candy"]
	if !found {
		t.Fatalf("inline candy absent from the scanned set (keys: %v)", candyDirKeys(dirs))
	}
	if src != root {
		t.Fatalf("inline candy SourceDir = %q, want the project root %q — a relative\n"+
			"`copy:` would resolve against the wrong directory, which is exactly the\n"+
			"breakage that deleting candy/charly-dev/bin/charly would then hide", src, root)
	}
}

// candyDirKeys returns a map's keys, for failure messages only.
func candyDirKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// releaseWorkflow = the release-binary workflow, the ONLY producer of the
// `charly-linux-<arch>` assets the distro package repos consume and of the
// `charly-plugins-linux-<arch>.tar.gz` assets the org pr-validator installs.
const releaseWorkflow = "../.github/workflows/release-binary.yml"

// TestReleaseWorkflowPublishesEveryArchitecture pins the arch set the release
// publishes, in each of the places an arch must appear to be fully shipped: a
// charly binary, a welded-plugin tarball, a CalVer stamp check, and an entry in
// the release upload list. An arch added to one of those but not the others
// ships a half-built release (a binary with no plugins, or an artifact that is
// built but never uploaded). The set is the amd64+arm64 pair.
//
// The check is deliberately shape-agnostic about WHERE the plugins land: amd64
// alone builds into unsuffixed `bin/plugins/` and regenerates each `.providers`
// (the native build can run `charly __plugin-providers`), while the cross arches
// use `bin/plugins-<arch>/` and COPY the manifests from amd64 — so the tarball
// name and the upload entry are the arch-invariant facts asserted here.
func TestReleaseWorkflowPublishesEveryArchitecture(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflow, err)
	}
	src := string(data)
	builder := releasePackageBuilder(t)
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatalf("parse %s: %v", releaseWorkflow, err)
	}

	arches := []string{"amd64", "arm64"}
	for _, a := range arches {
		// 1. The build job invokes the shared helper exactly once per architecture,
		// and that helper targets the requested architecture.
		mode := a + " bin/plugins charly-system.yml"
		if a == "amd64" {
			mode = "amd64-build"
		}
		call := "bash scripts/build-release-package.sh " + mode
		count := 0
		for _, step := range workflow.Jobs["build"].Steps {
			if strings.TrimSpace(step.Run) == call {
				count++
			}
		}
		if count != 1 {
			t.Errorf("release build invokes %q %d times, want one", call, count)
		}
		if build := "GOOS=linux GOARCH=" + goArchFor(a); !strings.Contains(builder, build) {
			t.Errorf("shared package builder has no %q build — the %s charly binary is never built", build, a)
		}
		// 2. The built binary path, written by that build.
		if bin := "charly-linux-" + a; !strings.Contains(builder, "bin/"+bin) {
			t.Errorf("shared package builder never names %q — the %s charly binary is not produced", bin, a)
		}
		// 3. The plugins tarball (the upload asset the package repos fetch).
		if tar := "charly-plugins-linux-" + a + ".tar.gz"; !strings.Contains(builder, tar) {
			t.Errorf("shared package builder never produces %q — %s would ship without its welded plugins", tar, a)
		}
		// 4. The per-arch CalVer stamp check. Cross binaries cannot execute on the
		// amd64 runner, so every non-native arch must appear in a `go version -m`
		// assertion; amd64 is verified by RUNNING `version`, so it is exempt.
		if a != "amd64" {
			if stamp := "go version -m bin/charly-linux-" + a; !strings.Contains(src, stamp) {
				t.Errorf("release-binary.yml does not verify %q — the %s artifact would ship unverified", stamp, a)
			}
		}
		// 5. The stripped-binary check must cover this arch's binary and plugins.
		for _, b := range []string{"bin/charly-linux-" + a, pluginDir(pluginDirSuffix(a))} {
			if !strings.Contains(src, b) {
				t.Errorf("release-binary.yml's stripped check does not cover %q for %s", b, a)
			}
		}
		// 6. Both artifacts must be in the release upload list, not merely built.
		for _, asset := range []string{"bin/charly-linux-" + a, "charly-plugins-linux-" + a + ".tar.gz"} {
			if !strings.Contains(src, "            "+asset+"\n") {
				t.Errorf("release-binary.yml does not upload %q — the %s artifact would be built but never published", asset, a)
			}
		}
	}

}

func TestReleasePackageRefusesMissingAndEmptyInputs(t *testing.T) {
	script := releasePackageBuilder(t)
	for _, mode := range []string{"amd64-archive", "arm64"} {
		for _, tc := range []struct{ file, diagnostic string }{
			{"input/plugin-test.providers", "missing or empty provider manifest for plugin-test@v2026.1.1"},
			{"input/system.yml", "missing or empty system plugin list: input/system.yml"},
		} {
			for _, absent := range []bool{false, true} {
				condition := "empty"
				if absent {
					condition = "absent"
				}
				t.Run(mode+"/"+filepath.Base(tc.file)+"/"+condition, func(t *testing.T) {
					root := t.TempDir()
					files := map[string]string{
						"scripts/build-release-package.sh": script,
						"bin/plugins/plugin-test":          "binary fixture",
						"runner/plugins.txt":               "plugin-test@v2026.1.1\n",
						"input/plugin-test.providers":      "subcommand:test\n",
						"input/system.yml":                 "plugin: {}\n",
					}
					if absent {
						delete(files, tc.file)
					} else {
						files[tc.file] = ""
					}
					for name, contents := range files {
						path := filepath.Join(root, name)
						if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					t.Setenv("CALVER", "2026.1.1")
					t.Setenv("RUNNER_TEMP", filepath.Join(root, "runner"))
					output, err := exec.Command("bash", filepath.Join(root, "scripts/build-release-package.sh"), mode, "input", "input/system.yml").CombinedOutput()
					var failed *exec.ExitError
					if !errors.As(err, &failed) || failed.ExitCode() != 1 || strings.TrimSpace(string(output)) != tc.diagnostic {
						t.Fatalf("want specific refusal %q; got %v, %q", tc.diagnostic, err, output)
					}
					filesOut, err := filepath.Glob(filepath.Join(root, "charly-plugins-*.tar.gz"))
					if err != nil || len(filesOut) != 0 {
						t.Fatalf("unexpected archive: %v (%v)", filesOut, err)
					}
				})
			}
		}
	}
}

func releasePackageBuilder(t *testing.T) string {
	t.Helper()
	const path = "../scripts/build-release-package.sh"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// goArchFor maps the artifact arch suffix to the GOARCH value the workflow passes.
func goArchFor(arch string) string {
	return arch
}

// pluginDirSuffix maps the artifact arch suffix to the workflow's plugin dir
// suffix: amd64 builds into the unsuffixed `bin/plugins/` (its native binary can
// regenerate the .providers manifests), the cross arches into `bin/plugins-<a>/`.
func pluginDirSuffix(arch string) string {
	if arch == "amd64" {
		return ""
	}
	return arch
}

// pluginDir renders the glob the workflow's stripped-binary loop uses for an
// arch, e.g. `bin/plugins/*` (amd64) or `bin/plugins-arm64/*`.
func pluginDir(suffix string) string {
	if suffix == "" {
		return "bin/plugins/*"
	}
	return "bin/plugins-" + suffix + "/*"
}

// refsInCandyList walks a manifest down `keys` to a `candy:` list — the authored
// `@github…:tag` pins the project closure vendors when that candy is composed —
// and returns repo path (`host/owner/repo`) -> the tag it is pinned at. A
// version-less ref (no `:tag`) tracks the default branch and is not a pin, so it
// is skipped. The walk is by key path rather than a typed struct because the two
// manifests declare the list under different candies (the project manifest under
// its `charly-dev:` candy, the packaged layer under `charly:`).
func refsInCandyList(t *testing.T, manifest string, keys ...string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatalf("read %s: %v", manifest, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", manifest, err)
	}
	var node any = doc
	for i, key := range keys {
		mapping, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("%s: %v is not a mapping", manifest, keys[:i])
		}
		node, ok = mapping[key]
		if !ok {
			t.Fatalf("%s has no %v", manifest, keys[:i+1])
		}
	}
	list, ok := node.([]any)
	if !ok {
		t.Fatalf("%s: %v is not a list", manifest, keys)
	}
	out := make(map[string]string, len(list))
	for _, item := range list {
		ref, ok := item.(string)
		if !ok {
			t.Fatalf("%s: %v carries a non-string entry %v", manifest, keys, item)
		}
		refPath, tag, ok := strings.Cut(strings.TrimPrefix(ref, "@"), ":")
		if !ok {
			continue
		}
		segs := strings.Split(refPath, "/")
		if len(segs) < 3 {
			t.Fatalf("%s: ref %q names no host/owner/repo", manifest, ref)
		}
		out[strings.Join(segs[:3], "/")] = tag
	}
	return out
}

// TestPackagingPluginPinsMatchTheProjectManifest — the packaged `charly` candy
// (packaging/charly.yml) ships the SAME plugin set the project manifest's
// `charly-dev:` candy (charly.yml: the local-source binary install the check beds
// build against) pins, at the SAME tags.
//
// The pairing is deliberate and was established by hand at charly
// `v2026.327.0947` ("the packaging manifest stops drifting from the binary's
// plugin set"), but nothing enforced it: the packaging tests assert plugin NAMES
// against scripts/host-command-plugins.txt, never the tags, so a manifest bump
// that edits one file and not the other passes every gate. Measured: an external
// builder's tag is what the CONNECT path vendors, so a packaged layer pinned at
// an older builder release ships the pre-fix plugin while the tree claims the
// new one — the stale-binary class that made every consumer check reading
// <home>/.pixi red (opencharly/pod-comfyui#51). This test makes such a
// half-cutover a red gate instead of a silent drift.
func TestPackagingPluginPinsMatchTheProjectManifest(t *testing.T) {
	project := refsInCandyList(t, rootCharlyYML, "charly-dev", "candy", "candy")
	pkg := refsInCandyList(t, candyCharlyYML, "charly", "candy", "candy")
	if len(pkg) == 0 {
		t.Fatalf("%s declares no pinned plugin ref", candyCharlyYML)
	}
	repos := make([]string, 0, len(pkg))
	for repo := range pkg {
		repos = append(repos, repo)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		projectTag, ok := project[repo]
		if !ok {
			t.Errorf("%s pins %s at %s, but %s does not pin it at all — the packaged layer would vendor a plugin the project closure never builds",
				candyCharlyYML, repo, pkg[repo], rootCharlyYML)
			continue
		}
		if projectTag != pkg[repo] {
			t.Errorf("%s pins %s at %s while %s pins it at %s — the packaged layer drifted from the binary's plugin set; bump BOTH manifests in one change",
				candyCharlyYML, repo, pkg[repo], rootCharlyYML, projectTag)
		}
	}
}

// TestReleaseWorkflowBuildsATagOnce pins the one-build-per-tag shape: two runs for one
// tag must not overlap, or the second replaces a published release's assets under the
// consumers that verify them by digest.
// TestReleaseWorkflowHasOneReleaseTrigger: the release workflow starts on the tag-on-merge
// completion and on a manual dispatch only. tag-on-merge creates every tag with the org App,
// whose tag push would fire `push: tags` as well, so a `push` trigger would start a second
// build of the same merge, by a path with no "already released" check.
func TestReleaseWorkflowHasOneReleaseTrigger(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflow, err)
	}
	var wf struct {
		On map[string]yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("parse %s: %v", releaseWorkflow, err)
	}
	got := slices.Sorted(maps.Keys(wf.On))
	if want := []string{"workflow_dispatch", "workflow_run"}; !slices.Equal(got, want) {
		t.Errorf("release-binary.yml triggers on %v, want %v: one release trigger, the tag-on-merge completion", got, want)
	}
}

// TestReleaseWorkflowLoadCheckUsesTheCurrentContract pins the release load check to
// commands the release binary actually serves: S3 removed the embedded plugin-box, so
// the retired `box validate` load check cannot run; the check proves every expected
// bundle member is present and on the grammar, runs the two standalone packaged
// self-tests and requires their exact success markers (not just exit 0), and matches
// BOTH baked-plugin warning forms (the `: ` connection start failure and the ` <bin>:`
// gate failure).
func TestReleaseWorkflowLoadCheckUsesTheCurrentContract(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflow, err)
	}
	src := string(data)
	if strings.Contains(src, "box validate") {
		t.Error("release-binary.yml still invokes the retired `box validate` command — S3 does not embed plugin-box")
	}
	for _, want := range []string{
		"review --self-test",
		"pipeline --self-test",
		"plugin-review self-test: ok (command:review resolves)",
		"pipeline self-test: ok",
		"binary is missing from the bundle",
		".providers manifest is missing from the bundle",
		"grep -q '^warning: baked plugin'",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("release-binary.yml lacks %q in the load/provider check", want)
		}
	}
	if strings.Count(src, "bash scripts/build-release-package.sh amd64-archive bin/plugins charly-system.yml") != 1 {
		t.Error("amd64 archive must consume the generated system list exactly once")
	}
	for _, want := range []string{"grep '^command:'", "sed 's/^command:/subcommand:/'"} {
		if !strings.Contains(src, want) {
			t.Errorf("release-binary.yml lacks %q in the load/provider check", want)
		}
	}
	builder := releasePackageBuilder(t)
	for _, want := range []string{"grep '^command:'", "subcommand:"} {
		if strings.Contains(builder, want) {
			t.Errorf("shared package builder contains provider normalization %q", want)
		}
	}
	if strings.Contains(src, "'^warning: baked plugin '") {
		t.Error("release-binary.yml's warning grep requires a space after `plugin`, missing the `warning: baked plugin: ...` start-phase form")
	}
}

func TestReleaseWorkflowBuildsATagOnce(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflow, err)
	}
	var wf struct {
		Jobs map[string]struct {
			Needs       string `yaml:"needs"`
			Concurrency struct {
				Group            string `yaml:"group"`
				CancelInProgress bool   `yaml:"cancel-in-progress"`
			} `yaml:"concurrency"`
			Outputs map[string]string `yaml:"outputs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("parse %s: %v", releaseWorkflow, err)
	}
	if wf.Jobs["tag"].Outputs["tag"] == "" {
		t.Error("no `tag` job outputs the tag the run is for")
	}
	build := wf.Jobs["build"]
	if build.Needs != "tag" || !strings.Contains(build.Concurrency.Group, "needs.tag.outputs.tag") {
		t.Errorf("build needs %q with concurrency group %q — it is not keyed by the run's tag", build.Needs, build.Concurrency.Group)
	}
	if build.Concurrency.CancelInProgress {
		t.Error("build cancels an in-progress release of its tag")
	}
}
