package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestDeployInstance_InheritsSourceBody pins D-DEP-9: a pod whose from: names another pod is an
// instance of it, so the source's body is its origin step of the defaults chain, while a pinned
// published port — an identity-bound value — stays the source's own and the instance's own fields
// win over the source's.
func TestDeployInstance_InheritsSourceBody(t *testing.T) {
	dir := t.TempDir()
	src := `web:
    pod:
        from: foo
        need:
            device:
                kvm: {}
        publish:
            http:
                port: 8080
            admin:
                port: auto
web2:
    pod:
        from: web
        publish:
            admin:
                address: 0.0.0.0
`
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	uf, _, err := LoadUnified(dir)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	dc := testProjectDeployConfig(uf)
	web, inst := dc.Deploy["web"], dc.Deploy["web2"]
	if inst.From != "web" {
		t.Fatalf("web2 from = %q, want web (the instance keeps its own from:)", inst.From)
	}
	if _, ok := inst.Need.Device["kvm"]; !ok {
		t.Fatalf("web2 need.device = %v, want kvm inherited from web", inst.Need.Device)
	}
	if web.Publish["http"].Port == nil {
		t.Fatalf("web keeps its pinned http port, got %+v", web.Publish["http"])
	}
	if pub, ok := inst.Publish["http"]; !ok || pub.Port != nil {
		t.Fatalf("web2 http publication = %+v, want inherited with no pinned port (identity-bound)", pub)
	}
	if got := inst.Publish["admin"].Address; got != "0.0.0.0" {
		t.Fatalf("web2 admin address = %q, want its own 0.0.0.0 over the source's", got)
	}
}

// TestIsInstanceOf pins D-DEP-9's scope: only a pod or vm naming a pod or vm, and a kubernetes
// naming a kubernetes, are instances; a volume clone (D-VOL-7), a capture box naming a deployment
// and every cross-family pair are not.
func TestIsInstanceOf(t *testing.T) {
	cases := []struct {
		child, source string
		want          bool
	}{
		{"pod", "pod", true},
		{"vm", "vm", true},
		{"pod", "vm", true},
		{"vm", "pod", true},
		{"kubernetes", "kubernetes", true},
		{"volume", "volume", false},
		{"box", "pod", false},
		{"", "pod", false},
		{"pod", "kubernetes", false},
		{"kubernetes", "pod", false},
		{"local", "local", false},
	}
	for _, c := range cases {
		if got := isInstanceOf(c.child, c.source); got != c.want {
			t.Errorf("isInstanceOf(%q, %q) = %v, want %v", c.child, c.source, got, c.want)
		}
	}
}
