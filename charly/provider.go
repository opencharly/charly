package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/opencharly/spec/spec"
)

// Provider serves one role word of DESIGN §4.2: a kind, verb, subcommand, type, api or host word.
type Provider interface {
	// Reserved is the reserved word this provider serves ("exampleprobe","cdp",
	// "box","local","pixi"). It is the registry key within the provider's Class.
	Reserved() string
	// Class is the DESIGN §4.2 role the reserved word belongs to. A word may exist in two
	// roles (e.g. "kubernetes" is both a kind and a verb), so the registry keys on
	// (Class, Reserved), never Reserved alone.
	Class() ProviderClass
	// Invoke runs one operation. op.Op names the method-table row or a charly-internal
	// selector; op.Params carries the row's payload JSON. Result.JSON is the reply's
	// payload JSON.
	Invoke(ctx context.Context, op *Operation) (*Result, error)
}

// ProviderClass is the extension family a reserved word belongs to. A plugin's
// `provides:` lists capabilities as "<class>:<word>" (e.g. "verb:exampleprobe").
type ProviderClass string

const (
	// The six role words of DESIGN §4.2 (_role): every registry key is one of these roles.
	ClassKind    ProviderClass = "kind"
	ClassVerb    ProviderClass = "verb"
	ClassCommand ProviderClass = "subcommand"
	ClassType    ProviderClass = "type"
	ClassAPI     ProviderClass = "api"
	ClassHost    ProviderClass = "host"
)

// providerClasses is the closed set of DESIGN §4.2 role words (D-ROLE-6): a plugin's
// `provides:` entry and every registry key carry one of these roles.
var providerClasses = map[ProviderClass]bool{
	ClassKind:    true,
	ClassVerb:    true,
	ClassCommand: true,
	ClassType:    true,
	ClassAPI:     true,
	ClassHost:    true,
}

// splitCapability parses a capability IDENTITY string "<class>:<word>[:<parent>]" as
// authored in a candy's `plugin.providers:` list. The optional THIRD segment exists ONLY
// for class=command — a command nests under a parent CLI word (e.g. "command:generate:box"
// for `charly box generate`) — so a non-command capability carrying a parent is malformed
// and rejected. parent is "" for every two-segment form. The wire form (proto
// ProvidedCapability.command_parent) is already structured; this parses the YAML-authored
// and `.providers`-baked strings only.
func splitCapability(s string) (class ProviderClass, word, parent string, ok bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "", "", "", false
	}
	c := ProviderClass(parts[0])
	if !providerClasses[c] || parts[1] == "" {
		return "", "", "", false
	}
	word = parts[1]
	if len(parts) == 3 {
		// The third segment is the command-only parent. A non-command or empty parent is
		// off-grammar: only commands nest, and a parent is a real word.
		if c != ClassCommand || parts[2] == "" {
			return "", "", "", false
		}
		parent = parts[2]
	}
	return c, word, parent, true
}

// providerKey is the name of a capability in the registry: `<class>:<word>`, and `:<parent>` after it for a
// command under another one.
func providerKey(class ProviderClass, word, parent string) string {
	if parent != "" {
		return string(class) + ":" + word + ":" + parent
	}
	return string(class) + ":" + word
}

// Operation is core's internal invocation envelope for a Provider. Params is the operation's payload JSON and Identity the authored node identity a kind row takes
// (#NodeInput.identity). Op is a charly-internal selector and never crosses the wire.
type Operation struct {
	Reserved string          `json:"reserved"`           // the reserved word
	Op       string          `json:"op"`                 // internal selector for the operation
	Params   json.RawMessage `json:"params"`             // operation payload JSON
	Env      json.RawMessage `json:"env"`                // operation context (unused by the typed rows)
	Identity string          `json:"identity,omitempty"` // the authored node identity (kind rows)
}

// Result is a provider call's reply: the row's payload JSON, decoded by the call site.
type Result struct {
	JSON json.RawMessage `json:"json"`
}

// PluginSchema is a plugin unit's CUE contract, obtained THROUGH the transport
// (gRPC Describe for an external, an in-proc handoff for a builtin) — never read
// from a candy's schema/ dir. CueSource is the package-less, SELF-CONTAINED .cue
// body the host splices onto its base schema (base & plugin) to validate authored
// plugin_input; InputDefs maps each provider key ("verb:externalprobe") to the CUE
// def that validates its plugin_input ("#ExternalprobeInput").
type PluginSchema struct {
	CueSource string
	InputDefs map[string]string
}

// PluginUnit is one plugin as the host sees it: its providers and its schema.
type PluginUnit struct {
	Providers []Provider
	Schema    PluginSchema
	// Requires is what the plugin declares that it needs of other plugins.
	Requires []spec.PluginRequirement
}

// Operation selectors (Operation.Op) are charly-internal string constants; they never cross the wire. This file re-exports
// no op constant (the ZERO-ALIASES rule enforced by TestNoAliasForms_ZeroPackageLevelReexports).

// marshalJSON encodes a value as raw JSON.
func marshalJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}
