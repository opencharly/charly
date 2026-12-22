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
	recordCoreCall("c-verb", hostCoreCall{Key: "verb:kube", Project: "proj", Identity: "web", Deadline: time.Now().Add(time.Minute)})
	recordCoreCall("c-host", hostCoreCall{Key: "host:core", Project: "proj", Identity: "web", Deadline: time.Now().Add(time.Minute)})
	recordCoreCall("c-api", hostCoreCall{Key: "api:build", Project: "proj", Identity: "web", Deadline: time.Now().Add(time.Minute)})
	recordCoreCall("c-kind", hostCoreCall{Key: "kind:vm", Project: "proj", Identity: "web", Deadline: time.Now().Add(time.Minute)})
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
	if _, err := authorizeHostRow("plugin-check", "check", "verb:kube", verbHdr, nodePayload); err == nil {
		t.Fatal("a direct verb check from a plugin must be denied (D-ROLE-7)")
	}
	if _, err := authorizeHostRow("plugin-check", "get", "host:core", []byte(`{"call_id":"c-host","key":"host:core","project":"proj"}`), nil); err == nil {
		t.Fatal("a host row must be answered by the host service, never relayed")
	}
	apiHdr := []byte(`{"call_id":"c-api","key":"api:build","project":"proj"}`)
	if _, err := authorizeHostRow("plugin-check", "call", "api:build", apiHdr, nil); err == nil {
		t.Fatal("an api key not listed by the caller must be denied")
	}
	kindHdr := []byte(`{"call_id":"c-kind","key":"kind:vm","project":"proj"}`)
	if _, err := authorizeHostRow("plugin-check", "venue", "kind:vm", kindHdr, nodePayload); err == nil {
		t.Fatal("a kind method must be denied while no project membership is wired")
	}
	if _, err := authorizeHostRow("plugin-check", "call", "api:build", []byte(`{"key":"api:build","project":"proj"}`), nil); err == nil {
		t.Fatal("a plugin-asserted call without a core record must be denied (D-PROTO-12)")
	}
	recordCoreCall("c-plain", hostCoreCall{Key: "api:build", Project: "", Identity: "web", Deadline: time.Now().Add(time.Minute)})
	if _, err := authorizeHostRow("plugin-check", "call", "api:build", []byte(`{"call_id":"c-plain","key":"api:build"}`), nil); err == nil {
		t.Fatal("a recorded call without a project must be denied")
	}
	hostAuthMu.Lock()
	delete(hostCoreCalls, "c-plain")
	hostAuthMu.Unlock()

	hostAuthMu.Lock()
	hostCallerAPIs["plugin-check"] = map[string]bool{"build": true}
	hostAuthMu.Unlock()
	recordProjectNodes("proj", map[string]bool{"web": true})

	if _, err := authorizeHostRow("plugin-check", "call", "api:build", apiHdr, nil); err != nil {
		t.Errorf("a listed api key must be permitted: %v", err)
	}
	if _, err := authorizeHostRow("other", "call", "api:build", apiHdr, nil); err == nil {
		t.Errorf("an api key must be permitted only for the caller that lists it")
	}
	if _, err := authorizeHostRow("plugin-record", "venue", "kind:vm", kindHdr, nodePayload); err != nil {
		t.Errorf("a kind method of a node in the call's project must be permitted: %v", err)
	}
	if _, err := authorizeHostRow("plugin-record", "venue", "kind:vm", []byte(`{"call_id":"c-kind","key":"kind:vm","project":"other"}`), nodePayload); err == nil {
		t.Errorf("a kind method outside the call's project must be denied")
	}
	if _, err := authorizeHostRow("plugin-record", "venue", "kind:vm", kindHdr, []byte(`{"identity":"other"}`)); err == nil {
		t.Errorf("a node outside the call's project must be denied")
	}
}

// TestAPluginMayCallTheApisItsCandyLists: core knows a plugin by its key, wherever it runs (D-CAP-5, D-PROTO-12).
func TestAPluginMayCallTheApisItsCandyLists(t *testing.T) {
	p := servingPlugin{Key: "github.com/acme/plugin-demo@v1", Provide: []spec.Key{"verb:probe"}, APIs: []spec.Word{"build", "sign"}}
	for _, dir := range []string{"/src/demo", ""} {
		p.Dir = dir
		knowCaller(t, p)
		for caller, known := range map[string]bool{p.Key: true, "verb:probe": false} {
			for api, listed := range map[string]bool{"build": true, "sign": true, "other": false} {
				if got := hostCallerListsAPI(caller, api); got != (known && listed) {
					t.Errorf("in %q: %s may call %s = %v", dir, caller, api, got)
				}
			}
		}
		forgetCaller(p)
	}
}

// inUse makes a project of one box the validated project of this process, for the length of the test.
func inUse(t *testing.T) *loadedProject {
	t.Helper()
	p, _ := loadOf(t, "web: {description: d, from: lib.base}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { outcome.Store(nil) })
	return p
}

// TestTheProjectRowAnswersANode (D-PROTO-2, the heading Resolution): a node of the project comes back as its kind
// resolved it, one that is none of its nodes is refused, and so is every node until the project is valid.
func TestTheProjectRowAnswersANode(t *testing.T) {
	recordCoreCall("c-proj", hostCoreCall{Key: "kind:pod", Project: "proj", Identity: "app", Deadline: time.Now().Add(time.Minute)})
	knowCaller(t, servingPlugin{Key: "demo@v1", Provide: []spec.Key{"kind:pod"}})
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-proj")
		hostAuthMu.Unlock()
	})
	ctx := withHostCaller(context.Background(), "demo@v1")
	header := []byte(`{"call_id":"c-proj","project":"proj"}`)
	if out, err := hostProjectRow(ctx, []byte(`{"identity":"web"}`), header); err == nil {
		t.Errorf("before the project is validated: %s", out)
	}
	inUse(t)
	out, err := hostProjectRow(ctx, []byte(`{"identity":"web"}`), header)
	var got spec.Resolved
	if err != nil || json.Unmarshal(out, &got) != nil || got.Kind != "candy" || got.Value["resolved"] != "web" {
		t.Errorf("web = %s, %v", out, err)
	}
	if out, err := hostProjectRow(ctx, []byte(`{"identity":"nowhere"}`), header); err == nil {
		t.Errorf("a node the project does not have: %s", out)
	}
}

// TestHostExecAllowed pins D-PROTO-12 on the exec host row: the caller must serve the venue's
// owning capability, the header must name a core-issued call, and the venue identity must be the
// call's node or a node in its project.
func TestHostExecAllowed(t *testing.T) {
	recordCoreCall("c-exec", hostCoreCall{Key: "kind:pod", Project: "proj", Identity: "web", Deadline: time.Now().Add(time.Minute)})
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

// knowCaller records what the plugin p may ask of core, for the length of the test.
func knowCaller(t *testing.T, p servingPlugin) {
	t.Helper()
	recordHostCaller(p)
	t.Cleanup(func() { forgetCaller(p) })
}

func forgetCaller(p servingPlugin) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	delete(hostCallerAPIs, p.Key)
	delete(hostCallerSecrets, p.Key)
	delete(hostCallerCaps, p.Key)
	delete(hostCallerPlugins, p.Key)
}
