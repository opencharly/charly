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

// ProviderClass is the extension family a reserved word belongs to. The
// `provide:` of a candy maps each role to its words; a registry key is `<role>:<word>`, such as
// `verb:command`.
type ProviderClass string

const (
	// The roles core itself writes in a registry key (D-ROLE-6).
	ClassKind    ProviderClass = "kind"
	ClassVerb    ProviderClass = "verb"
	ClassCommand ProviderClass = "subcommand"
	ClassType    ProviderClass = "type"
	ClassAPI     ProviderClass = "api"
	ClassHost    ProviderClass = "host"
)
