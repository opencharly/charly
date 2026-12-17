package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"go.yaml.in/yaml/v4"
)

// archImagePacmanConf is the shape of the archlinux base image's /etc/pacman.conf that the
// pacstrap builders inherit: the distro's repositories plus the image's own slimming rules,
// whose last line keeps pacman.conf and the mirrorlist from being extracted at all.
const archImagePacmanConf = `[options]
Architecture = auto
SigLevel    = Required DatabaseOptional
[core]
Include = /etc/pacman.d/mirrorlist
[extra]
Include = /etc/pacman.d/mirrorlist
[options]
NoExtract  = usr/share/help/* !usr/share/help/en* !usr/share/help/C/*
NoExtract  = usr/share/man/* usr/share/info/*
  NoExtract = etc/pacman.conf etc/pacman.d/mirrorlist
`

// TestPacstrapBuilderStripsContainerNoExtract runs the shared pacstrap builder's install script,
// up to the pacstrap call, against the archlinux image's pacman.conf, and asserts that no
// NoExtract rule is left in the config pacstrap installs the guest with.
//
// The mechanism it guards: pacstrap installs the guest with the builder container's pacman.conf,
// so any NoExtract rule left there applies to the guest rootfs. The builder deletes those rules
// before pacstrap, so every package's own files reach the guest — /etc/pacman.conf among them,
// which the guest's package installs read.
//
// Both template branches run: arch (no extra repos) and cachyos (extra repos merged into the
// config first), so the strip is proven on the config pacstrap really reads in each.
//
// HERMETIC: it parses the committed manifest directly (no loader, no @github resolution) and runs
// the script with every absolute path it touches re-rooted in a temporary directory.
func TestPacstrapBuilderStripsContainerNoExtract(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("no bash on PATH: %v", err)
	}
	raw, err := os.ReadFile("charly.yml")
	if err != nil {
		t.Fatalf("reading the committed manifest: %v", err)
	}
	var doc struct {
		Pacstrap struct {
			Builder struct {
				Phase struct {
					Install struct {
						Container string `yaml:"container"`
					} `yaml:"install"`
				} `yaml:"phase"`
			} `yaml:"builder"`
		} `yaml:"pacstrap"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parsing the committed manifest: %v", err)
	}
	script := doc.Pacstrap.Builder.Phase.Install.Container
	if !strings.Contains(script, "pacstrap ") {
		t.Fatalf("the pacstrap builder's install script carries no pacstrap call:\n%s", script)
	}
	tmpl, err := template.New("pacstrap-install").Parse(script)
	if err != nil {
		t.Fatalf("parsing the install template: %v", err)
	}

	for _, tc := range []struct {
		name, extra string
	}{
		{name: "arch", extra: ""},
		{name: "cachyos", extra: "[cachyos]\nServer = https://mirror.example/$arch/$repo\nSigLevel = Never"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			ctx := struct {
				Packages          []string
				ExtraPacmanConf   string
				RuntimePacmanConf string
			}{Packages: []string{"base"}, ExtraPacmanConf: tc.extra}
			if err := tmpl.Execute(&b, ctx); err != nil {
				t.Fatalf("rendering the install template: %v", err)
			}
			rendered := b.String()
			cut := strings.Index(rendered, "pacstrap -K")
			if cut < 0 {
				t.Fatalf("the rendered script carries no pacstrap call:\n%s", rendered)
			}
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
				t.Fatal(err)
			}
			conf := filepath.Join(root, "etc", "pacman.conf")
			if err := os.WriteFile(conf, []byte(archImagePacmanConf), 0o644); err != nil {
				t.Fatal(err)
			}
			pre := rendered[:cut]
			for _, abs := range []string{"/etc/", "/target", "/out"} {
				pre = strings.ReplaceAll(pre, abs, root+abs)
			}
			cmd := exec.Command("bash", "-c", pre)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("the script before pacstrap failed: %v\n%s\nscript:\n%s", err, out, pre)
			}
			got, err := os.ReadFile(conf)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(got), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "NoExtract") {
					t.Errorf("pacstrap would install the guest under the container's %q, so the guest "+
						"rootfs loses what it names (etc/pacman.conf among them):\n%s", strings.TrimSpace(line), got)
				}
			}
			for _, want := range []string{"[core]", "[extra]", "Include = /etc/pacman.d/mirrorlist"} {
				if !strings.Contains(string(got), want) {
					t.Errorf("the strip removed more than the NoExtract rules: %q is gone:\n%s", want, got)
				}
			}
			if tc.extra != "" && !strings.Contains(string(got), "[cachyos]") {
				t.Errorf("the distro's extra repository was not merged into the config:\n%s", got)
			}
		})
	}
}
