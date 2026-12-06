package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// testPublish is the CLI `--publish` layer for one endpoint: a pinned host port at 127.0.0.1.
func testPublish() map[string]spec.Publication {
	return map[string]spec.Publication{
		"page": {Port: &spec.PublicationPort{Pinned: 41235}, Address: "127.0.0.1"},
	}
}

// assertPublish checks that a decoded #PodStartOpts still carries the `page` publication.
func assertPublish(t *testing.T, got spec.PodStartOpts) {
	t.Helper()
	if len(got.Publish) != 1 {
		t.Fatalf("Publish = %#v (%d entries), want the one `page` entry — the --publish layer was dropped", got.Publish, len(got.Publish))
	}
	p, ok := got.Publish["page"]
	if !ok {
		t.Fatalf("Publish has no `page` entry: %#v", got.Publish)
	}
	if p.Port == nil || p.Port.Pinned != 41235 || p.Port.Auto {
		t.Fatalf("Publish[\"page\"].Port = %#v, want pinned 41235", p.Port)
	}
	if p.Address != "127.0.0.1" {
		t.Fatalf("Publish[\"page\"].Address = %q, want 127.0.0.1", p.Address)
	}
}

// TestPodStartPlanHookForwardsPublish proves the registered pod start plan hook — the
// lifecycleStartPlanHooks["pod"] closure in pod_lifecycle_dispatch.go — carries the podStartOpts
// Publish into the #PodStartOpts the deploy plugin resolves into the pod's published ports
// (D-PUB-1). Deleting `Publish: o.Publish` from that closure makes this test fail.
func TestPodStartPlanHookForwardsPublish(t *testing.T) {
	hook, ok := lifecycleStartPlanHooks["pod"]
	if !ok {
		t.Fatal("no start plan hook registered for word \"pod\"")
	}

	ctx := withPodStartOpts(context.Background(), podStartOpts{Publish: testPublish()})
	raw, err := hook(ctx, "check-pod", "default")
	if err != nil {
		t.Fatalf("pod start plan hook: %v", err)
	}

	var got spec.PodStartOpts
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal #PodStartOpts from %s: %v", raw, err)
	}
	assertPublish(t, got)
}

// TestPodStartOptsFromPayloadForwardsPublish proves the host-build start case's payload→opts
// mapping (host_build_pod_lifecycle_dispatch.go) carries the decoded #PodStartPayload Publish into
// the ctx-carried podStartOpts the plan hook reads. Deleting `Publish: p.Publish` from
// podStartOptsFromPayload makes this test fail.
func TestPodStartOptsFromPayloadForwardsPublish(t *testing.T) {
	opts := podStartOptsFromPayload(spec.PodStartPayload{
		Env:     []string{"A=B"},
		Publish: testPublish(),
	})
	if len(opts.Env) != 1 || opts.Env[0] != "A=B" {
		t.Fatalf("Env = %#v, want [A=B]", opts.Env)
	}
	assertPublish(t, spec.PodStartOpts{Publish: opts.Publish})
}
