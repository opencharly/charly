package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/opencharly/spec/spec"
)

// TestAuthorizeHostRow: host rows are never relayed, an
// api key needs the caller's need:/use: listing, a kind method needs a node in the call's project,
// and everything else (a direct verb check) is denied.
func TestAuthorizeHostRow(t *testing.T) {
	nodePayload, _ := json.Marshal(spec.NodeInput{Identity: "web", Body: spec.Opaque{}, Reference: map[string]spec.Resolved{}})
	recordCoreCall("c-verb", hostCoreCall{Key: "verb:kube", Project: "proj", Identity: "web", Context: t.Context()})
	recordCoreCall("c-host", hostCoreCall{Key: "host:core", Project: "proj", Identity: "web", Context: t.Context()})
	recordCoreCall("c-api", hostCoreCall{Key: "api:build", Project: "proj", Identity: "web", Context: t.Context()})
	recordCoreCall("c-kind", hostCoreCall{Key: "kind:vm", Project: "proj", Identity: "web", Context: t.Context()})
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
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "check", "verb:kube", verbHdr, nodePayload); err == nil {
		t.Fatal("a direct verb check from a plugin must be denied")
	}
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "get", "host:core", []byte(`{"call_id":"c-host","key":"host:core","project":"proj"}`), nil); err == nil {
		t.Fatal("a host row must be answered by the host service, never relayed")
	}
	apiHdr := []byte(`{"call_id":"c-api","key":"api:build","project":"proj"}`)
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "call", "api:build", apiHdr, nil); err == nil {
		t.Fatal("an api key not listed by the caller must be denied")
	}
	kindHdr := []byte(`{"call_id":"c-kind","key":"kind:vm","project":"proj"}`)
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "venue", "kind:vm", kindHdr, nodePayload); err == nil {
		t.Fatal("a kind method must be denied of a project core has no nodes of")
	}
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "call", "api:build", []byte(`{"key":"api:build","project":"proj"}`), nil); err == nil {
		t.Fatal("a plugin-asserted call without a core record must be denied (D-PROTO-12)")
	}
	recordCoreCall("c-plain", hostCoreCall{Key: "api:build", Project: "", Identity: "web", Context: t.Context()})
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "call", "api:build", []byte(`{"call_id":"c-plain","key":"api:build"}`), nil); err == nil {
		t.Fatal("a recorded call without a project must be denied")
	}
	hostAuthMu.Lock()
	delete(hostCoreCalls, "c-plain")
	hostAuthMu.Unlock()

	hostAuthMu.Lock()
	hostCallerAPIs["plugin-check"] = map[string]bool{"build": true}
	hostAuthMu.Unlock()
	recordProjectNodes("proj", map[string]bool{"web": true})

	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-check"), "call", "api:build", apiHdr, nil); err != nil {
		t.Errorf("a listed api key must be permitted: %v", err)
	}
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "other"), "call", "api:build", apiHdr, nil); err == nil {
		t.Errorf("an api key must be permitted only for the caller that lists it")
	}
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-record"), "venue", "kind:vm", kindHdr, nodePayload); err != nil {
		t.Errorf("a kind method of a node in the call's project must be permitted: %v", err)
	}
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-record"), "venue", "kind:vm", []byte(`{"call_id":"c-kind","key":"kind:vm","project":"other"}`), nodePayload); err == nil {
		t.Errorf("a kind method outside the call's project must be denied")
	}
	if _, err := authorizeHostRow(withHostCaller(t.Context(), "plugin-record"), "venue", "kind:vm", kindHdr, []byte(`{"identity":"other"}`)); err == nil {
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

// TestTheProjectRowAnswersANode (D-PROTO-2, DESIGN's heading "Resolution"): a node of the project comes back as its kind
// resolved it, one that is none of its nodes is refused, and so is every node until the project is valid.
func TestTheProjectRowAnswersANode(t *testing.T) {
	recordCoreCall("c-proj", hostCoreCall{Key: "kind:pod", Project: "proj", Identity: "app", Context: t.Context()})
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

// TestAResolveGetsNoOtherValue: a kind that asks for the value of the node it is resolving is told so at once, and
// so is a plugin it calls for that. Neither waits for itself.
func TestAResolveGetsNoOtherValue(t *testing.T) {
	p := inUse(t)
	knowCaller(t, servingPlugin{Key: "demo@v1", Provide: []spec.Key{"kind:candy"}})
	p.ask = func(ctx context.Context, _ servingPlugin, _, _ string, _ spec.Ref, _, _ any) error {
		recordCoreCall("c-resolve", hostCoreCall{Key: "kind:candy", Project: "proj", Identity: "web", Context: ctx})
		defer forgetCoreCall("c-resolve")
		_, err := hostProjectRow(withHostCaller(t.Context(), "demo@v1"), []byte(`{"identity":"web"}`), []byte(`{"call_id":"c-resolve"}`))
		return err
	}
	bounded, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := p.value(bounded, "web"); err == nil || !strings.Contains(err.Error(), "a node is being resolved") {
		t.Errorf("%v", err)
	}
}

// TestWhatAPluginAsksForEndsWithItsCall (D-PROTO-8): the request itself has no deadline, and its context goes on.
func TestWhatAPluginAsksForEndsWithItsCall(t *testing.T) {
	p := inUse(t)
	knowCaller(t, servingPlugin{Key: "demo@v1", Provide: []spec.Key{"kind:candy"}})
	p.ask = func(ctx context.Context, _ servingPlugin, _, _ string, _ spec.Ref, _, _ any) error {
		<-ctx.Done()
		return ctx.Err()
	}
	call, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	recordCoreCall("c-short", hostCoreCall{Key: "kind:candy", Project: "proj", Identity: "web", Context: call})
	t.Cleanup(func() { forgetCoreCall("c-short") })
	header := []byte(`{"call_id":"c-short"}`)
	request, cancel := context.WithTimeout(withHostCaller(t.Context(), "demo@v1"), 30*time.Second)
	defer cancel()
	if _, err := hostProjectRow(request, []byte(`{"identity":"web"}`), header); !errors.Is(err, context.DeadlineExceeded) || request.Err() != nil {
		t.Errorf("%v, the request %v", err, request.Err())
	}
}

// TestHostExecCall pins D-PROTO-12 on the exec host row: the caller must serve the venue's
// owning capability, the header must name a core-issued call, and the venue identity must be the
// call's node or a node in its project.
func TestHostExecCall(t *testing.T) {
	recordCoreCall("c-exec", hostCoreCall{Key: "kind:pod", Project: "proj", Identity: "web", Context: t.Context()})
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
	hdr := []byte(`{"call_id":"c-exec"}`)
	for name, tc := range map[string]struct {
		caller, identity, owner string
		header                  []byte
		want                    bool
	}{
		"the call's own deployment":                      {"plugin-substrate", "web", "kind:pod", hdr, true},
		"a node inside the call's project":               {"plugin-substrate", "sidecar", "kind:pod", hdr, true},
		"a venue outside the call's project":             {"plugin-substrate", "outside", "kind:pod", hdr, false},
		"a venue of a kind the caller does not serve":    {"plugin-substrate", "web", "kind:vm", hdr, false},
		"no call header":                                 {"plugin-substrate", "web", "kind:pod", nil, false},
		"an unknown call":                                {"plugin-substrate", "web", "kind:pod", []byte(`{"call_id":"unknown"}`), false},
		"a different plugin":                             {"plugin-other", "web", "kind:pod", hdr, false},
		"the call of another plugin, on a venue it owns": {"plugin-other", "web", "kind:vm", hdr, false},
	} {
		if got := hostExecCall(withHostCaller(t.Context(), tc.caller), tc.identity, tc.owner, tc.header) != nil; got != tc.want {
			t.Errorf("%s: may exec = %v", name, got)
		}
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
}

// TestWhatCoreDoesForARequestHasTheTimeOfBoth (D-PROTO-8): of the request, and of the call it is made for.
func TestWhatCoreDoesForARequestHasTheTimeOfBoth(t *testing.T) {
	for _, c := range []struct{ call, request, want time.Duration }{
		{time.Hour, time.Second, time.Second}, {time.Second, time.Hour, time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			call, endCall := context.WithTimeout(t.Context(), c.call)
			defer endCall()
			request, endRequest := context.WithTimeout(withHostCaller(t.Context(), "demo@v1"), c.request)
			defer endRequest()
			ctx, end := hostCoreCall{Context: call}.within(request)
			defer end()
			deadline, _ := ctx.Deadline()
			if left := time.Until(deadline); left != c.want || hostCallerFrom(ctx) != "demo@v1" {
				t.Errorf("%s of a request in %s of a call are %s, for %s", c.request, c.call, left, hostCallerFrom(ctx))
			}
			<-ctx.Done()
			synctest.Wait()
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Errorf("it ends with %v", ctx.Err())
			}
		})
	}
	request, cancel := context.WithCancel(t.Context())
	ctx, end := hostCoreCall{Context: t.Context()}.within(request)
	defer end()
	cancel()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Errorf("a cancelled request leaves %v", ctx.Err())
	}
}
