package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/opencharly/spec/spec"
)

// host_authorizer.go — D-ROLE-7's closed permission list for a request a plugin sends to its host
// service: core permits a request by its key's role — a `host` row as §4.6 states (answered by the
// host service itself, never relayed), an `api` key the caller's plugin candy lists under `need:`
// or `use:` (D-CAP-5), or a `kind` method of a node in the call's project; every other request is
// answered `denied`.
//
// The caller is derived by core (D-PROTO-12): the per-plugin host socket (out-of-process) or the
// in-proc call sets the caller on ctx before the relay runs — never from anything the plugin
// asserts on the wire.

type hostCallerKey struct{}

// withHostCaller threads the calling plugin's identity onto ctx.
func withHostCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, hostCallerKey{}, caller)
}

// hostCallerFrom returns the calling plugin's identity, or "" when core did not set one.
func hostCallerFrom(ctx context.Context) string {
	c, _ := ctx.Value(hostCallerKey{}).(string)
	return c
}

// hostCallerListsAPI reports whether caller's plugin candy lists apiWord under need: or use:
// (D-CAP-5). Core wires the lookup; unset (no listing known) denies the request.
var hostCallerListsAPI = func(caller, apiWord string) bool { return false }

// hostNodeInCallProject reports whether node is in the call's project (D-ROLE-7: "a kind method of
// a node in the call's project"). Core wires the lookup against the loaded project; unset denies.
var hostNodeInCallProject = func(project, node string) bool { return false }

// authorizeHostRow applies D-ROLE-7 to a plugin-originated request for row of key.
func authorizeHostRow(caller, row, key string, headerJSON, payload []byte) error {
	parts := strings.Split(key, ":")
	if len(parts) < 2 || len(parts) > 3 || parts[1] == "" {
		return fmt.Errorf("denied: key %q is not <role>:<word>[:<parent>] (D-ROLE-6)", key)
	}
	role, word := parts[0], parts[1]
	if len(parts) == 3 && role != string(ClassCommand) {
		return fmt.Errorf("denied: key %q carries a parent outside the subcommand role", key)
	}
	switch role {
	case "host":
		return fmt.Errorf("denied: host row %s is answered by the host service, not relayed", row)
	case "api":
		if hostCallerListsAPI(caller, word) {
			return nil
		}
		return fmt.Errorf("denied: caller %q does not list api:%s under need: or use:", caller, word)
	case "kind":
		var h struct {
			Project string `json:"project"`
		}
		_ = json.Unmarshal(headerJSON, &h)
		var node spec.NodeInput
		_ = json.Unmarshal(payload, &node)
		if h.Project != "" && node.Identity != "" && hostNodeInCallProject(h.Project, string(node.Identity)) {
			return nil
		}
		return fmt.Errorf("denied: %s is not a kind method of a node in the call's project", key)
	}
	return fmt.Errorf("denied: a plugin may not call %s", key)
}
