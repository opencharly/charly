package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"text/template"

	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

var updatePackageInstallGolden = flag.Bool("update-package-install-golden", false, "rewrite testdata/package_install_render.golden from the embedded vocabulary")

// packageInstallCells returns every distro format's install-phase template cell in the embedded
// vocabulary, keyed `<distro>/<format>/<cell>`.
func packageInstallCells(t *testing.T) map[string]string {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(embeddedCharlyDefaults, &doc); err != nil {
		t.Fatalf("parsing the embedded vocabulary: %v", err)
	}
	cells := map[string]string{}
	for name, node := range doc {
		formats := dig(node, "distro", "format")
		for format, def := range formats {
			for cell, tmpl := range dig(def, "phase", "install") {
				if s, ok := tmpl.(string); ok {
					cells[name+"/"+format+"/"+cell] = s
				}
			}
		}
	}
	if len(cells) == 0 {
		t.Fatal("the embedded vocabulary declares no install-phase cells")
	}
	return cells
}

func dig(v any, keys ...string) map[string]any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	m, _ := v.(map[string]any)
	return m
}

// installTemplateFuncs stands in for the install templates' function map, which the sdk owns
// and core does not import (D-MOD-1). Functions that decide a branch behave as the real ones do
// (the stdlib string tests, `default`, `quote`, `anyRepoHasURL`); the rest render a fixed
// marker. Both sides of every comparison render through these same functions, so a byte-identical
// render pins the vocabulary's own text.
var installTemplateFuncs = template.FuncMap{
	"cacheMounts":      func(any) string { return "<cacheMounts>" },
	"cacheMountsOwned": func(any, any, any) string { return "<cacheMountsOwned>" },
	"cacheMountsAuto":  func(any, any, any) string { return "<cacheMountsAuto>" },
	"quote":            func(s any) string { return strconv.Quote(fmt.Sprint(s)) },
	"default": func(val, fallback any) any {
		if val == nil || fmt.Sprint(val) == "" {
			return fallback
		}
		return val
	},
	"splitFirst": func(s, sep string) string { return strings.SplitN(s, sep, 2)[0] },
	"replace":    strings.ReplaceAll,
	"join":       func(any, string) string { return "<join>" },
	"shquote":    func(s any) string { return "'" + fmt.Sprint(s) + "'" },
	"hasSuffix":  strings.HasSuffix,
	"hasPrefix":  strings.HasPrefix,
	"pkgName":    func(s string) string { return s },
	"anyRepoHasURL": func(repos []map[string]any) bool {
		for _, r := range repos {
			if r["url"] != nil {
				return true
			}
		}
		return false
	},
}

func renderInstallCell(t *testing.T, key, tmpl string, ctx *spec.InstallContext) string {
	t.Helper()
	parsed, err := template.New(key).Funcs(installTemplateFuncs).Parse(tmpl)
	if err != nil {
		t.Fatalf("parsing %s: %v", key, err)
	}
	var b strings.Builder
	if err := parsed.Execute(&b, ctx); err != nil {
		t.Fatalf("rendering %s: %v", key, err)
	}
	return b.String()
}

// withPackageContexts are the install contexts every format cell has always rendered: packages,
// with and without a repository.
var withPackageContexts = []struct {
	name string
	ctx  *spec.InstallContext
}{
	{"packages", &spec.InstallContext{Packages: []string{"jq", "tailscale"}}},
	{"packages and a repo", &spec.InstallContext{Packages: []string{"charly"}, Repos: []map[string]any{{
		"name": "charly", "server": "https://example.invalid/arch/", "url": "https://example.invalid/repo",
		"key": "https://example.invalid/key.gpg", "gpgkey": "https://example.invalid/RPM-GPG-KEY",
		"suite": "stable", "components": "main",
	}}}},
}

// TestPackageInstallRenderWithPackagesIsUnchanged pins every format's install cell, rendered with
// packages, byte for byte against the golden captured before the repo-only split: a section that
// installs packages renders exactly what it always rendered.
func TestPackageInstallRenderWithPackagesIsUnchanged(t *testing.T) {
	cells := packageInstallCells(t)
	keys := make([]string, 0, len(cells))
	for k := range cells {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, c := range withPackageContexts {
			fmt.Fprintf(&b, "=== %s (%s)\n%s\n", k, c.name, renderInstallCell(t, k, cells[k], c.ctx))
		}
	}
	golden := filepath.Join("testdata", "package_install_render.golden")
	if *updatePackageInstallGolden {
		if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != string(want) {
		t.Errorf("the with-packages install renders changed; diff them against %s", golden)
	}
}

// TestPackageInstallRenderRepoOnlyConfiguresWithoutInstalling covers the section a check instance
// leaves with repositories and no package (its only package is the build under test, D-CHK-4):
// every format's cell still configures the repositories and installs nothing — pac refreshes
// with `pacman -Sy`, never an empty `pacman -Syu`, which would upgrade the whole system — and a
// pac repository of the build under test is configured, but not as a system-upgrade source.
func TestPackageInstallRenderRepoOnlyConfiguresWithoutInstalling(t *testing.T) {
	repo := map[string]any{"name": "charly", "server": "https://example.invalid/arch/", "url": "https://example.invalid/repo",
		"key": "https://example.invalid/key.gpg", "gpgkey": "https://example.invalid/RPM-GPG-KEY", "build_under_test": true}
	for key, tmpl := range packageInstallCells(t) {
		if strings.HasPrefix(key, "alpine/") {
			continue // no charly package is built for apk, so no apk section is ever left repo-only
		}
		got := renderInstallCell(t, key, tmpl, &spec.InstallContext{Repos: []map[string]any{repo}})
		if !strings.Contains(got, "example.invalid") {
			t.Errorf("%s: the repo-only render configures no repository:\n%s", key, got)
		}
		for _, install := range []string{"pacman -Syu", "pacman -S ", "apt-get install", "dnf install -y --enable-repo"} {
			if strings.Contains(got, install) {
				t.Errorf("%s: the repo-only render installs (%q):\n%s", key, install, got)
			}
		}
		if strings.HasPrefix(key, "arch/") {
			if !strings.Contains(got, `Usage = Sync Search Install`) || !strings.HasSuffix(strings.TrimSpace(got), "pacman -Sy --noconfirm") {
				t.Errorf("%s: a build-under-test pac repo must be sync/search/install only and refreshed with pacman -Sy:\n%s", key, got)
			}
		}
	}
}
