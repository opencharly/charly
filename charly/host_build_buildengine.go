package main

// host_build_buildengine.go — the two `buildengine-*` reverse legs the PLUGIN-SIDE build-engine
// RESOLVE (candy/plugin-build/resolve.go) reaches the host for. The resolve ORCHESTRATION, the
// drive model, the loader, the scans, the refs fetch, and the namespace walk all run plugin-side;
// what is left here is exactly what a separate Go module structurally cannot do:
//
//   - "buildengine-connect-plugins" — registers the project's build-time plugin candies into
//     providerRegistry (clause M, the plugin-loading mechanism itself);
//   - "buildengine-context-ignore-baseline" — serves a directive read out of charly's OWN
//     //go:embed charly.yml (clause B/D — a static fact of THIS binary, unreachable from another
//     module).
//
// Class-generic action-noun kinds (never provider words — the F11 uniform-API gate), mirroring
// host_build_loader_floor.go's loader-* legs one level up the stack. Each kind DEFINES a
// mechanism the host runs; a leg that only CALLS one on a plugin's behalf is not a kind here —
// the defines-vs-calls test.

// baselineContextIgnore is the parsed directive the leg above serves. It lives HERE, with its only
// reader. Parsed once at package-var init; a malformed or empty embed PANICS — this is a build-time
// invariant of the binary's own embedded charly.yml, never a runtime input a project can influence.
var baselineContextIgnore = parseEmbeddedContextIgnoreBaseline()

func parseEmbeddedContextIgnoreBaseline() []string {
	var doc struct {
		ContextIgnoreBaseline []string `yaml:"context_ignore_baseline"`
	}
	unmarshalEmbeddedDefaults(&doc)
	if len(doc.ContextIgnoreBaseline) == 0 {
		panic("host build: embedded charly.yml has no context_ignore_baseline: directive")
	}
	return doc.ContextIgnoreBaseline
}

// B12 regression gate: see host_build_buildengine_test.go
