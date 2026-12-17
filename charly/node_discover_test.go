package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestLoadUnified_NodeForm_Discovery proves discovered node-form candy + box
// manifests load: a candy dir (lazy From → scanCandy → node-form parseCandyYAML)
// and a box dir (normalized inline).
func TestLoadUnified_NodeForm_Discovery(t *testing.T) {
	dir := t.TempDir()
	must := func(p, body string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must(filepath.Join(dir, "charly.yml"), `discover:
  - candy
  - box
fedora-os:
  os:
    description: Fedora OS.
    family: fedora
    package_manager: dnf
    init: {container: supervisord, system: systemd}
fedora-src:
  source:
    oci: quay.io/fedora/fedora:43
    description: Fedora image.
    os: fedora-os
`)
	must(filepath.Join(dir, "candy", "redis", "charly.yml"), `redis:
  description: in-memory store
  step:
    - check: the binary exists
      command: test -x /usr/bin/redis-server
`)
	must(filepath.Join(dir, "box", "coder", "charly.yml"), `coder:
  description: coder box
  from: fedora-src
  require: [redis]
`)
	uf, _, err := LoadUnified(dir)
	if err != nil {
		t.Fatalf("LoadUnified with node-form discovery: %v", err)
	}
	cfg := uf.ProjectConfig()
	cands, err := ProjectCandies(uf, dir)
	if err != nil {
		t.Fatalf("ProjectCandies: %v", err)
	}
	if cands["redis"] == nil {
		t.Errorf("discovered node-form candy redis not loaded; got %d candies", len(cands))
	}
	if _, ok := cfg.Box["coder"]; !ok {
		t.Errorf("discovered node-form box coder not loaded; boxes present: %v", boxConfigKeys(cfg))
	}
}

func boxConfigKeys(c *spec.Config) []string {
	out := make([]string, 0, len(c.Box))
	for k := range c.Box {
		out = append(out, k)
	}
	return out
}
