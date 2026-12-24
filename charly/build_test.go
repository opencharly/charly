package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"text/template"

	"github.com/opencharly/spec/spec"
)

// testPacstrapMicroarchRe, testRenderPacstrapExtraConf and testRenderRuntimePacmanConf copy the pure renderers of
// sdk/buildkit, because core does not import the kits of the sdk.
var testPacstrapMicroarchRe = regexp.MustCompile(`x86_64_v[0-9]+`)

func testRenderPacstrapExtraConf(p *spec.Pacstrap) string {
	if p == nil || len(p.ExtraRepos) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var microarch []string
	for _, r := range p.ExtraRepos {
		for _, m := range testPacstrapMicroarchRe.FindAllString(r.Server, -1) {
			if !seen[m] {
				seen[m] = true
				microarch = append(microarch, m)
			}
		}
	}
	sort.Strings(microarch)

	var b strings.Builder
	if len(microarch) > 0 {
		fmt.Fprintf(&b, "[options]\nArchitecture = x86_64 %s\n", strings.Join(microarch, " "))
	}
	for _, r := range p.ExtraRepos {
		fmt.Fprintf(&b, "[%s]\nServer = %s\n", r.Name, r.Server)
		if r.SigLevel != "" {
			fmt.Fprintf(&b, "SigLevel = %s\n", r.SigLevel)
		}
	}
	return b.String()
}

func testRenderRuntimePacmanConf(p *spec.Pacstrap) (string, error) {
	if p == nil || strings.TrimSpace(p.RuntimePacmanConf) == "" {
		return "", nil
	}
	tmpl, err := template.New("runtime_pacman_conf").Parse(p.RuntimePacmanConf)
	if err != nil {
		return "", fmt.Errorf("parsing runtime_pacman_conf template: %w", err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, p); err != nil {
		return "", fmt.Errorf("rendering runtime_pacman_conf: %w", err)
	}
	return b.String(), nil
}

// TestCachyosRuntimePacmanConf: the pacman.conf of a booted guest takes its repositories from extra_repo, the one
// list of them. cachyos-extra is in neither configuration, because it serves no usable database.
func TestCachyosRuntimePacmanConf(t *testing.T) {
	distroCfg, _ := buildVocabulary(t)
	cachyos, ok := distroCfg.Distro["cachyos"]
	if !ok || cachyos.Pacstrap == nil {
		t.Fatal("cachyos distro / pacstrap missing from charly.yml")
	}
	if !strings.Contains(cachyos.Pacstrap.RuntimePacmanConf, ".ExtraRepos") {
		t.Errorf("runtime_pacman_conf must derive its repo list from extra_repo via {{ range .ExtraRepos }} (single source), got:\n%s", cachyos.Pacstrap.RuntimePacmanConf)
	}
	rc, err := testRenderRuntimePacmanConf(cachyos.Pacstrap)
	if err != nil {
		t.Fatalf("renderRuntimePacmanConf: %v", err)
	}
	if rc == "" {
		t.Fatal("rendered runtime_pacman_conf is empty — guests boot with no /etc/pacman.conf and add_layer pac installs fail")
	}
	for _, want := range []string{"[options]", "SigLevel = Never", "[cachyos-v3]", "[cachyos-core-v3]", "[cachyos]", "Include = /etc/pacman.d/mirrorlist"} {
		if !strings.Contains(rc, want) {
			t.Errorf("rendered runtime_pacman_conf missing %q:\n%s", want, rc)
		}
	}
	if strings.Contains(rc, "cachyos-extra") {
		t.Errorf("runtime_pacman_conf must NOT include cachyos-extra:\n%s", rc)
	}
	if strings.Contains(testRenderPacstrapExtraConf(cachyos.Pacstrap), "cachyos-extra") {
		t.Errorf("install (extra_repo) config must NOT include cachyos-extra either — single source of truth")
	}
}
