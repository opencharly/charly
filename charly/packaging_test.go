package main

// packaging_test.go — the charly candy's `packaging:` section
// (packaging/charly.yml) is the single source of truth for native-package
// metadata: `charly release-package` (sdk/packagekit) reads ONLY it, and the
// per-distro package repos pass it to the plugin as --candy. There are no pkg/*
// PKGBUILD/spec/control files; this file asserts (a) the section parses into the
// spec.Packaging type with every entry a plain package name, (b) the systemd: unit
// section the package ships (the systemd-started charly MCP server's units)
// and that it ships no /etc/charly/charly.yml, and (c) what the release workflow publishes.

import (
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
// sdk/packagekit builds (archlinux, deb, rpm) and msix, which it does not build: an entry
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
// no native package exists.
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
// `virtctl port-forward` (the managed alias `prepare-venue` publishes). Arch ships it AUR-only (`virtctl-bin` → optdepend, like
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

// TestPackagingSystemdDeclarations — the packaging.systemd section ships two
// non-autostarting charly-mcp units (system + user scope), both binding the MCP
// server to loopback only on the HOST (--listen 127.0.0.1:18765; a
// pod/VM deployment overrides with --listen 0.0.0.0:18765) and both with
// the working directory /etc/charly. sdk/packagekit renders them to
// /usr/lib/systemd/{system,user}/<name>.service. Neither starts by itself: the
// user starts one with systemctl start / systemctl --user start.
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
			t.Errorf("unit %q restart = %q, want on-failure", u.Scope, u.Restart)
		}
		if u.Working_directory != "/etc/charly" {
			t.Errorf("unit %q working_directory = %q, want /etc/charly (the directory of the system project)", u.Scope, u.Working_directory)
		}
		byScope[u.Scope] = u
	}
	if byScope["system"] == nil {
		t.Fatal("no system-scope unit (rendered to /usr/lib/systemd/system/charly-mcp.service)")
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

// TestPackagingShipsNoSystemProject: the package ships no system configuration. charly reads
// /etc/charly/charly.yml when the keeper wrote one, so neither a packaging field nor a step of the plan may
// put a file there.
func TestPackagingShipsNoSystemProject(t *testing.T) {
	data, err := os.ReadFile(candyCharlyYML)
	if err != nil {
		t.Fatalf("read %s: %v", candyCharlyYML, err)
	}
	// The raw tree shows a `packaging.config:` field, which a typed struct would leave out.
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
			t.Error("packaging.config is declared; the package must NOT ship /etc/charly/charly.yml")
		}
	}
	if plan, ok := body["plan"].([]any); ok {
		for _, st := range plan {
			sm, _ := st.(map[string]any)
			cmd, _ := sm["command"].(string)
			if strings.Contains(cmd, "/etc/charly/charly.yml") {
				t.Errorf("packaging plan step %v ships /etc/charly/charly.yml; that path is only read", sm["run"])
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

// TestDistroRepoInstallDeclared — the charly candy's `distro:` section must
// declare the charly package + a signed repo entry for every distro the
// release workflow publishes (debian, ubuntu, fedora, arch). The
// distro repo install is the canonical binary source for box compositions
// (there is no baked `copy: bin/charly` step); a box composing the candy without these entries would have no
// charly binary.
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
// local-source install for charly check beds ONLY (the only `copy:
// bin/charly` step, resolved relative to the REPO ROOT — charly-dev is declared in
// charly.yml, and a candy's SourceDir is its declaring file's dir). A copy step in `charly`
// would install a file its published candy does not have, because bin/charly is gitignored.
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

// releaseWorkflow is the workflow that publishes a release.
const releaseWorkflow = "../.github/workflows/release-binary.yml"

// TestTheReleaseIsTheBinaryAlone: a release publishes the binary of each architecture and the metadata its
// packages are built from, and no plugin file, because the binary carries its built-in plugins (D-CORE-4).
// scripts/check-release.sh has run the binary alone before the upload, and the release is a pre-release.
func TestTheReleaseIsTheBinaryAlone(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				If   string `yaml:"if"`
				Run  string `yaml:"run"`
				Uses string `yaml:"uses"`
				With struct {
					Files      string `yaml:"files"`
					Prerelease bool   `yaml:"prerelease"`
					MakeLatest string `yaml:"make_latest"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	checked, published := false, false
	for _, step := range workflow.Jobs["build"].Steps {
		if strings.TrimSpace(step.Run) == "bash scripts/check-release.sh bin/charly-linux-amd64" && step.If == "env.SKIP != 'true'" {
			checked = true
		}
		if !strings.HasPrefix(step.Uses, "softprops/action-gh-release@") {
			continue
		}
		published = true
		if !checked {
			t.Error("the release is published before its binary is checked")
		}
		if !step.With.Prerelease || step.With.MakeLatest != "false" {
			t.Error("the release becomes the latest one")
		}
		want := []string{"bin/charly-linux-amd64", "bin/charly-linux-arm64", "charly-candy-charly.yml"}
		if got := strings.Fields(step.With.Files); !slices.Equal(got, want) {
			t.Errorf("the release publishes %v, want %v", got, want)
		}
	}
	if !published {
		t.Error("no step publishes the release")
	}
	if stamp := "go version -m bin/charly-linux-arm64"; !strings.Contains(string(data), stamp) {
		t.Errorf("the arm64 binary, which cannot run on the runner, is published without %q", stamp)
	}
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

// TestPackagingPluginPinsMatchTheProjectManifest: the packaged `charly` candy (packaging/charly.yml) and the
// `charly-dev` candy the check beds build (charly.yml) ship the same plugins at the same tags. With a tag
// that differs, the package would ship another release than the one the check beds prove.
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
			t.Errorf("%s pins %s at %s, but %s does not pin it: the package would ship a plugin no check bed has",
				candyCharlyYML, repo, pkg[repo], rootCharlyYML)
			continue
		}
		if projectTag != pkg[repo] {
			t.Errorf("%s pins %s at %s while %s pins it at %s — the package would ship another release than the one the check beds prove; move both in one change",
				candyCharlyYML, repo, pkg[repo], rootCharlyYML, projectTag)
		}
	}
}

// TestReleaseWorkflowHasOneReleaseTrigger: the release workflow starts on the tag-on-merge
// completion and on a manual dispatch only. tag-on-merge creates every tag with the org App,
// whose tag push would fire `push: tags` as well, so a `push` trigger would start a second
// build of the same merge, which does not ask whether the tag is released.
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

// TestOnlyACompleteReleaseIsPublished (D-PLUG-11): one step of the workflow publishes, and only after the step before it
// found no difference between the plugins of the binary and those DESIGN names. That step runs here as it is written,
// with a `go` that answers as the comparison would.
func TestOnlyACompleteReleaseIsPublished(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				If   string `yaml:"if"`
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	comparison, published := "", 0
	for _, job := range wf.Jobs {
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "COMPLETE=") {
				if comparison != "" || published > 0 {
					t.Error("the comparison is not the one step before the release that decides")
				}
				comparison = step.Run
			}
			if strings.Contains(step.Uses, "release") || strings.Contains(step.Run, "gh release create") || strings.Contains(step.Run, "gh release upload") {
				published++
				if step.If != "env.RELEASE_TAG != '' && env.COMPLETE == 'true'" {
					t.Errorf("a release is published if %q", step.If)
				}
			}
		}
	}
	if published != 1 || comparison == "" {
		t.Fatalf("%d steps publish a release, want 1, after the comparison %q", published, comparison)
	}
	for name, c := range map[string]struct {
		answers, decides string
		ends             bool
	}{
		"no difference":          {"exit 0", "COMPLETE=true\n", false},
		"a word is missing":      {"echo missing kind:pod", "", false},
		"it cannot be told":      {"exit 1", "", true},
		"it runs the comparison": {`case "$*" in *./internal/builtinwords*) exit 1;; esac`, "", true},
	} {
		dir := t.TempDir()
		decided := filepath.Join(dir, "decided")
		for file, text := range map[string]string{"bin/go": "#!/bin/sh\n" + c.answers + "\n", "charly/go.mod": "", "decided": ""} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		run := exec.Command("bash", "-e", "-c", comparison)
		run.Dir, run.Env = dir, append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "GITHUB_ENV="+decided)
		out, err := run.CombinedOutput()
		if got, _ := os.ReadFile(decided); string(got) != c.decides || (err != nil) != c.ends {
			t.Errorf("%s: it decided %q, %v: %s", name, got, err, out)
		}
	}
}

// TestReleaseWorkflowBuildsATagOnce pins the one-build-per-tag shape: two runs for one
// tag must not overlap, or the second replaces a published release's assets under the
// consumers that verify them by digest.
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
