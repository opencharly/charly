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
	nodePayload, _ := json.Marshal(spec.NodeInput{Identity: "web", Body: spec.Opaque{}, Reference: map[string]spec.Resolved{}})
	recordCoreCall("c-verb", "verb:kube", "proj", "web")
	recordCoreCall("c-host", "host:core", "proj", "web")
	recordCoreCall("c-api", "api:build", "proj", "web")
	recordCoreCall("c-kind", "kind:vm", "proj", "web")
	hostAuthMu.Lock()
	hostCallerCaps["plugin-check"] = map[string]bool{"verb:kube": true, "host:core": true, "api:build": true, "kind:vm": true}
	hostCallerCaps["other"] = map[string]bool{"api:build": true}
	hostCallerCaps["plugin-record"] = map[string]bool{"kind:vm": true}
	hostAuthMu.Unlock()
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-verb")
		delete(hostCoreCalls, "c-host")
		delete(hostCoreCalls, "c-api")
		delete(hostCoreCalls, "c-kind")
		delete(hostCallerAPIs, "plugin-check")
		delete(hostCallerCaps, "plugin-check")
		delete(hostCallerCaps, "other")
		delete(hostCallerCaps, "plugin-record")
		delete(hostProjectNodes, "proj")
		hostAuthMu.Unlock()
	})

	verbHdr := []byte(`{"call_id":"c-verb","key":"verb:kube","project":"proj"}`)
	if err := authorizeHostRow("plugin-check", "check", "verb:kube", verbHdr, nodePayload); err == nil {
		t.Fatal("a direct verb check from a plugin must be denied (D-ROLE-7)")
	}
	if err := authorizeHostRow("plugin-check", "get", "host:core", []byte(`{"call_id":"c-host","key":"host:core","project":"proj"}`), nil); err == nil {
		t.Fatal("a host row must be answered by the host service, never relayed")
	}
	apiHdr := []byte(`{"call_id":"c-api","key":"api:build","project":"proj"}`)
	if err := authorizeHostRow("plugin-check", "call", "api:build", apiHdr, nil); err == nil {
		t.Fatal("an api key not listed by the caller must be denied")
	}
	kindHdr := []byte(`{"call_id":"c-kind","key":"kind:vm","project":"proj"}`)
	if err := authorizeHostRow("plugin-check", "venue", "kind:vm", kindHdr, nodePayload); err == nil {
		t.Fatal("a kind method must be denied while no project membership is wired")
	}
	if err := authorizeHostRow("plugin-check", "call", "api:build", []byte(`{"key":"api:build","project":"proj"}`), nil); err == nil {
		t.Fatal("a plugin-asserted call without a core record must be denied (D-PROTO-12)")
	}
	recordCoreCall("c-plain", "api:build", "", "web")
	if err := authorizeHostRow("plugin-check", "call", "api:build", []byte(`{"call_id":"c-plain","key":"api:build"}`), nil); err == nil {
		t.Fatal("a recorded call without a project must be denied")
	}
	hostAuthMu.Lock()
	delete(hostCoreCalls, "c-plain")
	hostAuthMu.Unlock()

	hostAuthMu.Lock()
	hostCallerAPIs["plugin-check"] = map[string]bool{"build": true}
	hostAuthMu.Unlock()
	recordProjectNodes("proj", map[string]bool{"web": true})

	if err := authorizeHostRow("plugin-check", "call", "api:build", apiHdr, nil); err != nil {
		t.Errorf("a listed api key must be permitted: %v", err)
	}
	if err := authorizeHostRow("other", "call", "api:build", apiHdr, nil); err == nil {
		t.Errorf("an api key must be permitted only for the caller that lists it")
	}
	if err := authorizeHostRow("plugin-record", "venue", "kind:vm", kindHdr, nodePayload); err != nil {
		t.Errorf("a kind method of a node in the call's project must be permitted: %v", err)
	}
	if err := authorizeHostRow("plugin-record", "venue", "kind:vm", []byte(`{"call_id":"c-kind","key":"kind:vm","project":"other"}`), nodePayload); err == nil {
		t.Errorf("a kind method outside the call's project must be denied")
	}
	if err := authorizeHostRow("plugin-record", "venue", "kind:vm", kindHdr, []byte(`{"identity":"other"}`)); err == nil {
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
	digest := projectDigestForDir(root)
	oldDigest := currentProjectDigest()
	t.Cleanup(func() {
		setActiveProjectDigest(oldDigest)
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-proj")
		delete(hostProjectRoots, digest)
		delete(hostProjectNodes, digest)
		delete(hostCallerCaps, "plugin-substrate")
		delete(hostCallerPlugins, "plugin-substrate")
		hostAuthMu.Unlock()
	})
	setActiveProjectDigest(digest)
	recordProjectRoot(digest, root)
	recordCoreCall("c-proj", "kind:web", digest, "web")
	recordPluginCandyAPIs("plugin-substrate", testCandy("substrate",
		spec.CandyModel{}, spec.CandyView{IsPlugin: true, PluginProviders: []string{"kind:web"}}))
	header := []byte(`{"call_id":"c-proj","project":"` + digest + `"}`)
	ctx := withHostCaller(context.Background(), "plugin-substrate")

	payload, _ := json.Marshal(map[string]any{"identity": root})
	out, err := hostProjectRow(ctx, payload, header)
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
	if !hostNodeInCallProject(digest, "web") {
		t.Fatalf("project %s does not list node web", digest)
	}
	nodePayload, _ := json.Marshal(map[string]any{"identity": "web"})
	nodeOut, err := hostProjectRow(ctx, nodePayload, header)
	if err != nil {
		t.Fatalf("hostProjectRow node: %v", err)
	}
	var nodeRes spec.Resolved
	if err := json.Unmarshal(nodeOut, &nodeRes); err != nil || nodeRes.Kind == "" {
		t.Fatalf("node row reply = %s err=%v, want a resolved node", nodeOut, err)
	}
	outside := t.TempDir()
	writeFixture(t, outside, "charly.yml", fedoraSourceNodes)
	outsidePayload, _ := json.Marshal(map[string]any{"identity": outside})
	if _, err := hostProjectRow(ctx, outsidePayload, header); err == nil {
		t.Fatal("an arbitrary directory outside the call's project must be denied")
	}
	hdr, err := rowHeader("kind:web", "web", time.Time{})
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

// TestHostExecAllowed pins D-PROTO-12 on the exec host row: the caller must serve the venue's
// owning capability, the header must name a core-issued call, and the venue identity must be the
// call's node or a node in its project.
func TestHostExecAllowed(t *testing.T) {
	recordCoreCall("c-exec", "kind:pod", "proj", "web")
	recordProjectNodes("proj", map[string]bool{"web": true, "sidecar": true})
	hostAuthMu.Lock()
	hostCallerCaps["plugin-substrate"] = map[string]bool{"kind:pod": true}
	hostCallerCaps["plugin-other"] = map[string]bool{"kind:vm": true}
	hostAuthMu.Unlock()
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-exec")
		delete(hostProjectNodes, "proj")
		delete(hostCallerCaps, "plugin-substrate")
		delete(hostCallerCaps, "plugin-other")
		hostAuthMu.Unlock()
	})
	allowed := hostExecAllowed("plugin-substrate")
	hdr := []byte(`{"call_id":"c-exec"}`)
	if !allowed(context.Background(), "web", "kind:pod", hdr) {
		t.Error("the call's own deployment must be executable")
	}
	if !allowed(context.Background(), "sidecar", "kind:pod", hdr) {
		t.Error("a node inside the call's project must be executable")
	}
	if allowed(context.Background(), "outside", "kind:pod", hdr) {
		t.Error("a venue outside the call's project must be denied")
	}
	if allowed(context.Background(), "web", "kind:vm", hdr) {
		t.Error("a venue whose owner the caller does not serve must be denied")
	}
	if allowed(context.Background(), "web", "kind:pod", nil) {
		t.Error("an exec without the core call header must be denied")
	}
	if allowed(context.Background(), "web", "kind:pod", []byte(`{"call_id":"unknown"}`)) {
		t.Error("an exec naming an unknown call must be denied")
	}
	if hostExecAllowed("plugin-other")(context.Background(), "web", "kind:pod", hdr) {
		t.Error("a different plugin must not exec this venue")
	}
}
