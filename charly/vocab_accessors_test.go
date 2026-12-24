package main

// vocab_accessors_test.go — helpers that read the build vocabulary back out of a unified file.

import "github.com/opencharly/spec/spec"

// Builders reconstructs the name-keyed multi-stage builder vocabulary from
// uf.PluginKinds["builder"] (the `builder` plugin kind, candy/plugin-builder). Builder bodies decode
// purely — no registry resolve leg.
func Builders(uf *spec.UnifiedFile) map[string]*spec.BuilderDef {
	return spec.DecodePluginKindMap[spec.BuilderDef](uf, "builder")
}
