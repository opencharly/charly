package main

import (
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// TestDeployBoxConfig_DisposableRoundTrip: a written `disposable: true` and lifecycle are read back.
func TestDeployBoxConfig_DisposableRoundTrip(t *testing.T) {
	yamlStr := `
disposable: true
lifecycle: dev
`
	var c spec.DeployNode
	if err := yaml.Unmarshal([]byte(yamlStr), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !c.IsDisposable() {
		t.Error("DeployNode.IsDisposable() = false; want true")
	}
	if got := c.LifecycleTag(); got != "dev" {
		t.Errorf("LifecycleTag = %q; want dev", got)
	}
}

// TestDeployBoxConfig_LifecycleAloneDoesNotAuthorize: only `disposable: true` allows a rebuild.
func TestDeployBoxConfig_LifecycleAloneDoesNotAuthorize(t *testing.T) {
	yamlStr := `lifecycle: dev`
	var c spec.DeployNode
	if err := yaml.Unmarshal([]byte(yamlStr), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.IsDisposable() {
		t.Fatal("DeployNode{Lifecycle: dev}.IsDisposable() = true; want false.")
	}
}

// TestMultipleInstances_IndependentFlags — two deploy entries for
// the same image with different disposable values must behave
// independently (the multi-instance requirement).
func TestMultipleInstances_IndependentFlags(t *testing.T) {
	yamlStr := `
provides:
  registry: localhost
deploy:
  fedora-coder:
    lifecycle: prod
  fedora-coder-dev:
    lifecycle: dev
  fedora-coder-qa:
    lifecycle: qa
    disposable: true
  fedora-coder-scratch:
    disposable: true
`
	var cfg struct {
		Deploy map[string]spec.DeployNode `yaml:"deploy"`
	}
	if err := yaml.Unmarshal([]byte(yamlStr), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	tests := []struct {
		key  string
		want bool
	}{
		{"fedora-coder", false},        // lifecycle: prod, no disposable → false
		{"fedora-coder-dev", false},    // lifecycle: dev, no disposable → false
		{"fedora-coder-qa", true},      // explicit disposable: true
		{"fedora-coder-scratch", true}, // explicit disposable: true
	}
	for _, tc := range tests {
		e, ok := cfg.Deploy[tc.key]
		if !ok {
			t.Fatalf("image %q missing", tc.key)
		}
		if got := e.IsDisposable(); got != tc.want {
			t.Errorf("%s.IsDisposable() = %v; want %v", tc.key, got, tc.want)
		}
	}
}

// TestDeployNode_DisposableFalseRoundTrip: a written `disposable: false` is read as false, and an absent one as absent.
func TestDeployNode_DisposableFalseRoundTrip(t *testing.T) {
	var pods map[string]spec.DeployNode
	src := "locked-pod: {disposable: false}\nopen-pod: {disposable: true}\nbare-pod: {lifecycle: dev}\n"
	if err := yaml.Unmarshal([]byte(src), &pods); err != nil {
		t.Fatal(err)
	}
	locked, open, bare := pods["locked-pod"], pods["open-pod"], pods["bare-pod"]
	if locked.Disposable == nil || *locked.Disposable || locked.IsDisposable() {
		t.Errorf("locked-pod: disposable = %v, want false", locked.Disposable)
	}
	if open.Disposable == nil || !*open.Disposable || !open.IsDisposable() {
		t.Errorf("open-pod: disposable = %v, want true", open.Disposable)
	}
	if bare.Disposable != nil || bare.IsDisposable() {
		t.Errorf("bare-pod: disposable = %v, want it absent", bare.Disposable)
	}
}
