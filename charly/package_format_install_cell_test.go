package main

import (
	"os"
	"testing"

	"go.yaml.in/yaml/v4"
)

// TestEveryPackageFormatWithContainerInstallAlsoDeclaresHost: a package format that installs in a container also
// installs on a host. It parses the committed file itself and needs no network.
func TestEveryPackageFormatWithContainerInstallAlsoDeclaresHost(t *testing.T) {
	path := "charly.yml" // the committed manifest sits beside this test (cwd is <repo>/charly/)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("cannot read the committed manifest %s: %v", path, err)
	}

	// Top level maps distro name -> node, but it also carries scalars and lists (providers, pacstrap,
	// ovmf_paths, ...), so each node is decoded into the distro shape individually and a non-distro
	// node simply does not match. No loader is used, so no @github ref is resolved and no network is
	// touched (R3) — while the SHIPPED manifest is still the file under test.
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &top); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	type installCells struct {
		Host      string `yaml:"host"`
		Container string `yaml:"container"`
	}
	type formatNode struct {
		Phase struct {
			Install *installCells `yaml:"install"`
		} `yaml:"phase"`
	}

	checked, distros := 0, 0
	for dname, node := range top {
		var d struct {
			Distro struct {
				Format map[string]formatNode `yaml:"format"`
			} `yaml:"distro"`
		}
		if err := node.Decode(&d); err != nil || d.Distro.Format == nil {
			continue
		}
		distros++
		for fname, f := range d.Distro.Format {
			if f.Phase.Install == nil || f.Phase.Install.Container == "" {
				continue // not a package-installing format
			}
			checked++
			if f.Phase.Install.Host == "" {
				t.Errorf("distro %q format %q declares a container: install cell but NO host: cell — "+
					"on a host venue (target: local) it installs nothing, silently, while `deploy del` still "+
					"records a package-remove op. Mirror the deb/rpm cells.", dname, fname)
			}
		}
	}
	if checked == 0 {
		t.Fatalf("the assertion never ran: %d distro node(s) in %s, none declaring a container: install cell",
			distros, path)
	}
	t.Logf("checked %d container-install format(s) across %d distro(s)", checked, distros)
}
