package main

import (
	"slices"

	"github.com/opencharly/spec/spec"
)

// provider is one key of a running plugin. Whether the plugin is built in or has its own process makes no
// difference to a caller (D-PROTO-3).
type provider struct {
	*pluginInstance
	plugin string // its key, `repo@rev`
	key    spec.Key
}

// serves reports whether the plugin lists the method for the key (D-PROTO-5).
func (p provider) serves(method string) bool {
	return slices.Contains(p.methods[p.key], spec.Word(method))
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
