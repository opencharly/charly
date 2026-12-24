package main

import (
	"context"
	"encoding/json"
	"strings"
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
	// Invoke runs one operation: op.Params is its input and Result.JSON its answer, both as JSON.
	Invoke(ctx context.Context, op *Operation) (*Result, error)
}

// ProviderClass is the extension family a reserved word belongs to. A plugin's
// `.providers` file lists them as "<class>:<word>" (e.g. "verb:exampleprobe").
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

// providerClasses is the closed set of DESIGN §4.2 role words (D-ROLE-6). Every line of a
// `.providers` file and every registry key carries one of them.
var providerClasses = map[ProviderClass]bool{
	ClassKind:    true,
	ClassVerb:    true,
	ClassCommand: true,
	ClassType:    true,
	ClassAPI:     true,
	ClassHost:    true,
}

// splitCapability parses one line of a `.providers` file: `<class>:<word>`, and `:<parent>` after it for a
// command under another one, such as `subcommand:generate:box` for `charly box generate`.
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

// Operation is one call of a Provider.
type Operation struct {
	Reserved string          `json:"reserved"`           // the reserved word
	Op       string          `json:"op"`                 // the operation
	Params   json.RawMessage `json:"params"`             // operation payload JSON
	Env      json.RawMessage `json:"env"`                // the context of the operation
	Identity string          `json:"identity,omitempty"` // the name of the node, for a kind
}

// Result is a provider call's reply: the row's payload JSON, decoded by the call site.
type Result struct {
	JSON json.RawMessage `json:"json"`
}
