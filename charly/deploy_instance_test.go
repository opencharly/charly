package main

import (
	"testing"
)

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

// TestWithoutIdentityBound pins the values D-DEP-9 leaves an instance's own, for each kind that can
// be an instance: a pod's or vm's pinned publication port and implicit volume placement, and a
// cluster's kube context, kubeconfig and the host port of its nodes' mapped ports.
func TestWithoutIdentityBound(t *testing.T) {
	pod := withoutIdentityBound(map[string]any{
		"need": map[string]any{"gpu": true},
		"publish": map[string]any{
			"http":  map[string]any{"port": float64(8080), "address": "0.0.0.0"},
			"admin": map[string]any{"port": "auto"},
		},
		"mount": map[string]any{
			"data":   map[string]any{"path": "/data", "host": "/srv/data", "type": "bind"},
			"shared": map[string]any{"path": "/s", "name": "cache", "host": "/srv/cache", "type": "bind"},
		},
	})
	publish := pod["publish"].(map[string]any)
	if _, pinned := publish["http"].(map[string]any)["port"]; pinned {
		t.Errorf("a pinned publication port was inherited: %v", publish["http"])
	}
	if publish["http"].(map[string]any)["address"] != "0.0.0.0" || publish["admin"].(map[string]any)["port"] != "auto" {
		t.Errorf("a non-identity publication field was dropped: %v", publish)
	}
	mount := pod["mount"].(map[string]any)
	if _, ok := mount["data"].(map[string]any)["host"]; ok {
		t.Errorf("an implicit volume's placement was inherited: %v", mount["data"])
	}
	if mount["shared"].(map[string]any)["host"] != "/srv/cache" {
		t.Errorf("a named volume's mount lost its placement: %v", mount["shared"])
	}
	if pod["need"] == nil {
		t.Errorf("an ordinary field was dropped: %v", pod)
	}

	cluster := withoutIdentityBound(map[string]any{
		"kubeconfig_context": "kind-a",
		"kubeconfig":         "/home/u/.kube/a",
		"storage":            map[string]any{"name": "fast"},
		"node": map[string]any{
			"w1": map[string]any{"control_plane": false, "port": map[string]any{"container": float64(80), "host": float64(8081)}},
		},
	})
	if _, ok := cluster["kubeconfig_context"]; ok {
		t.Errorf("the kube context was inherited: %v", cluster)
	}
	if _, ok := cluster["kubeconfig"]; ok {
		t.Errorf("the kubeconfig file was inherited: %v", cluster)
	}
	if cluster["storage"] == nil {
		t.Errorf("an ordinary cluster field was dropped: %v", cluster)
	}
	port := cluster["node"].(map[string]any)["w1"].(map[string]any)["port"].(map[string]any)
	if _, ok := port["host"]; ok || port["container"] != float64(80) {
		t.Errorf("a node's mapped host port was inherited, or its container port lost: %v", port)
	}
}
