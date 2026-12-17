package main

import (
	"encoding/json"
	"testing"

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

	oldAPI, oldNode := hostCallerListsAPI, hostNodeInCallProject
	t.Cleanup(func() { hostCallerListsAPI, hostNodeInCallProject = oldAPI, oldNode })
	hostCallerListsAPI = func(caller, word string) bool { return caller == "plugin-check" && word == "build" }
	hostNodeInCallProject = func(project, node string) bool { return project == "proj" && node == "web" }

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
