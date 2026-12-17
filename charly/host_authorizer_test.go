package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
)

// TestAuthorizeHostRow pins D-ROLE-7's closed permission list: host rows are never relayed, an
// api key needs the caller's need:/use: listing, a kind method needs a node in the call's project,
// and everything else (a direct verb check) is denied.
func TestAuthorizeHostRow(t *testing.T) {
	hdr := []byte(`{"key":"verb:kube","project":"proj"}`)
	nodePayload, _ := json.Marshal(spec.NodeInput{Identity: "web", Body: spec.Opaque{}, Reference: map[string]spec.Resolved{}})

	if err := authorizeHostRow("plugin-check", "check", "verb:kube", hdr, nodePayload); err == nil {
		t.Fatal("a direct verb check from a plugin must be denied (D-ROLE-7)")
	}
	if err := authorizeHostRow("plugin-check", "get", "host:core", hdr, nil); err == nil {
		t.Fatal("a host row must be answered by the host service, never relayed")
	}
	if err := authorizeHostRow("plugin-check", "call", "api:build", []byte(`{"key":"api:build"}`), nil); err == nil {
		t.Fatal("an api key not listed by the caller must be denied")
	}
	if err := authorizeHostRow("plugin-check", "venue", "kind:vm", []byte(`{"key":"kind:vm","project":"proj"}`), nodePayload); err == nil {
		t.Fatal("a kind method must be denied while no project membership is wired")
	}

	hostAuthMu.Lock()
	hostCallerAPIs["plugin-check"] = map[string]bool{"build": true}
	hostAuthMu.Unlock()
	recordProjectNodes("proj", map[string]bool{"web": true})
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCallerAPIs, "plugin-check")
		delete(hostProjectNodes, "proj")
		hostAuthMu.Unlock()
	})

	if err := authorizeHostRow("plugin-check", "call", "api:build", []byte(`{"key":"api:build"}`), nil); err != nil {
		t.Errorf("a listed api key must be permitted: %v", err)
	}
	if err := authorizeHostRow("other", "call", "api:build", []byte(`{"key":"api:build"}`), nil); err == nil {
		t.Errorf("an api key must be permitted only for the caller that lists it")
	}
	if err := authorizeHostRow("plugin-record", "venue", "kind:vm", []byte(`{"key":"kind:vm","project":"proj"}`), nodePayload); err != nil {
		t.Errorf("a kind method of a node in the call's project must be permitted: %v", err)
	}
	if err := authorizeHostRow("plugin-record", "venue", "kind:vm", []byte(`{"key":"kind:vm","project":"other"}`), nodePayload); err == nil {
		t.Errorf("a kind method outside the call's project must be denied")
	}
	if err := authorizeHostRow("plugin-record", "venue", "kind:vm", []byte(`{"key":"kind:vm","project":"proj"}`), []byte(`{"identity":"other"}`)); err == nil {
		t.Errorf("a node outside the call's project must be denied")
	}
}

// TestPluginCandyAPIsRecordedFromNeedAndUse drives the real production lookup:
// recordPluginCandyAPIs reads the candy's `need: api:` and `use: api:` entries and registers them
// under both the plugin's name (the out-of-process socket caller) and its provider keys (in-proc
// callers).
func TestPluginCandyAPIsRecordedFromNeedAndUse(t *testing.T) {
	model := spec.CandyModel{
		Need: &spec.CandyNeed{Api: map[string]struct{}{"build": {}}},
		Use:  &spec.CandyUse{Api: map[string]struct{}{"sign": {}}},
	}
	view := spec.CandyView{IsPlugin: true, PluginProviders: []string{"verb:demoprobe"}}
	recordPluginCandyAPIs("plugin-demo", testCandy("demo", model, view))
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCallerAPIs, "plugin-demo")
		delete(hostCallerAPIs, "verb:demoprobe")
		hostAuthMu.Unlock()
	})
	for _, caller := range []string{"plugin-demo", "verb:demoprobe"} {
		if !hostCallerListsAPI(caller, "build") || !hostCallerListsAPI(caller, "sign") {
			t.Fatalf("%s: need/use api words not recorded", caller)
		}
		if hostCallerListsAPI(caller, "other") {
			t.Fatalf("%s: an unlisted api word was permitted", caller)
		}
	}
}

// TestHostProjectRowLoadsAndRegistersProject drives the real project row over a fixture project:
// the materialized project comes back as a #Resolved value, the project digest is carried in the
// call header, and the project's node identities are reachable by the D-ROLE-7 kind arm.
func TestHostProjectRowLoadsAndRegistersProject(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", fedoraSourceNodes+`web:
  description: web image
  from: fedora-src
`)
	payload, _ := json.Marshal(map[string]any{"identity": root})
	out, err := hostProjectRow(context.Background(), payload, nil)
	if err != nil {
		t.Fatalf("hostProjectRow: %v", err)
	}
	var res spec.Resolved
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode #Resolved: %v", err)
	}
	if res.Kind != "project" || res.Value == nil || res.Digest == "" {
		t.Fatalf("project row reply = %+v, want kind project, value and digest", res)
	}
	digest := currentProjectDigest()
	if digest == "" {
		t.Fatal("no active project digest after loading the project")
	}
	if !hostNodeInCallProject(digest, "web") {
		t.Fatalf("project %s does not list node web", digest)
	}
	hdr, err := rowHeader("kind:web", time.Time{})
	if err != nil {
		t.Fatalf("rowHeader: %v", err)
	}
	var h callHeader
	if err := json.Unmarshal(hdr, &h); err != nil {
		t.Fatalf("decode call header: %v", err)
	}
	if h.Project != digest {
		t.Fatalf("call header project = %q, want %q", h.Project, digest)
	}
}
