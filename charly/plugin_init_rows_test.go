package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestCompiledInInitKindServesResolveRow drives the compiled-in released plugin-init through the
// S3 path end to end: providerRegistry (registerCompiledPlugin at init) -> inprocProvider ->
// invokeRow over the Charly service's `resolve` row (#NodeInput with the kind:init call header) ->
// #ResolveOutput value. It proves the row adapter and the in-proc server wiring with a real
// released plugin.
func TestCompiledInInitKindServesResolveRow(t *testing.T) {
	prov, ok := providerRegistry.ResolveKind("init")
	if !ok {
		t.Fatal("kind:init is not registered — the compiled-in plugin-init did not wire through registerCompiledPlugin")
	}
	req := spec.InitResolveRequest{Config: &spec.InitResolveInput{
		Init: json.RawMessage(`{"management_tool":"systemd","entrypoint":["/sbin/init"]}`),
	}}
	out, err := invokeTyped[spec.InitResolveRequest, json.RawMessage](context.Background(), prov, "init", opResolve, req)
	if err != nil {
		t.Fatalf("invokeTyped(kind:init resolve): %v", err)
	}
	var reply spec.InitResolveReply
	if err := json.Unmarshal(out, &reply); err != nil {
		t.Fatalf("decode InitResolveReply: %v (%s)", err, out)
	}
	if reply.Resolved == nil {
		t.Fatalf("plugin-init resolve returned no resolved init: %s", out)
	}
	if reply.Resolved.ManagementTool != "systemd" {
		t.Errorf("Resolved.ManagementTool = %q, want systemd", reply.Resolved.ManagementTool)
	}
}
