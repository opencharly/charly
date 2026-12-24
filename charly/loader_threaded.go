package main

import (
	"errors"

	"sort"
	"strings"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
)

// loader_threaded.go — the project directory and the `--repo` target of a command line, and the snapshot of
// kind words that the parser tests read.

// authoredDefName renders a kind word as the name of its authored definition: `vm` gives `Vm`.
func authoredDefName(word string) string {
	if word == "" {
		return ""
	}
	return strings.ToUpper(word[:1]) + word[1:]
}

// joinCueSources turns N complete CUE files into ONE compilable file: a single package clause,
// the union of their imports, and their bodies. A gate's Source is compiled on its own (the
// receiving process never sees the base), so a join that kept each file's package clause produced
// invalid CUE and every gate failed to compile.
func joinCueSources(files []string) string {
	pkg := ""
	imports := map[string]bool{}
	bodies := make([]string, 0, len(files))
	for _, f := range files {
		var body []string
		inImportBlock := false
		for _, line := range strings.Split(f, "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(trimmed, "package "):
				if pkg == "" {
					pkg = trimmed
				}
				continue
			case strings.HasPrefix(trimmed, "import \""):
				imports[trimmed] = true
				continue
			case trimmed == "import (":
				inImportBlock = true
				continue
			case inImportBlock && trimmed == ")":
				inImportBlock = false
				continue
			case inImportBlock:
				if trimmed != "" {
					imports["import "+trimmed] = true
				}
				continue
			}
			body = append(body, line)
		}
		bodies = append(bodies, strings.Join(body, "\n"))
	}
	if pkg == "" {
		pkg = "package schema"
	}
	names := make([]string, 0, len(imports))
	for im := range imports {
		names = append(names, im)
	}
	sort.Strings(names)
	return pkg + "\n" + strings.Join(names, "\n") + "\n" + strings.Join(bodies, "\n")
}

func loaderThreaded() spec.Threaded {
	t := spec.Threaded{
		Kinds:                    map[string]bool{},
		DeploySubstrates:         map[string]bool{},
		StructuralKinds:          map[string]bool{},
		StructuralDeclaredFields: map[string]map[string]bool{},
		DeployDeclaredFields:     map[string]map[string]bool{},
		DeployTraits:             map[string]*spec.DeployTraits{},
		ExternalDeploySubstrates: map[string]bool{},
	}
	for _, p := range providerRegistry.allProviders() {
		if p.Class() != ClassKind {
			continue
		}
		t.Kinds[p.Reserved()] = true
		if dc, ok := p.(spec.DeployTraitsCarrier); ok && dc.DeclaredDeployTraits() != nil {
			t.DeploySubstrates[p.Reserved()] = true
		}
	}
	// A gate is compiled alone, so each one carries the sources of all plugins (D-SCH-1, D-SCH-3).
	t.KindGates = map[string]spec.KindGate{}
	pluginSchemas.mu.Lock()
	src := make([]string, 0, len(pluginSchemas.srcSeen))
	for s := range pluginSchemas.srcSeen {
		src = append(src, s)
	}
	sort.Strings(src)
	// The served sources are FULL CUE files: each carries its own package clause and imports.
	// Joining them verbatim produces invalid CUE (`package` twice, imports mid-stream), and the
	// gate then fails to compile — so the join hoists ONE package clause and the union of the
	// imports, and concatenates the bodies. That is the only form kindDefFor can compile alone.
	joined := joinCueSources(src)
	for key, def := range pluginSchemas.inputDefs {
		// The registry key is `class:word` (providerKey), NOT `class/word`: splitting on the
		// wrong separator left every gate map EMPTY, and the fill silently fell back to the
		// envelope — the defect that kept the vm defaults unresolvable.
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 || ProviderClass(parts[0]) != ClassKind {
			continue
		}
		// The gate resolves the AUTHORED body, not the wire value. A plugin declares its wire
		// input (`#VmValue`, a union with the deploy-value shape); the body an author writes is
		// `#Vm`, declared in the same served source. Resolving the union refuses authored
		// fixtures for a field the OTHER arm requires (opencharly/opencharly#1048), so the
		// authored def wins when the schema declares it under the schema's own naming rule.
		// The two shapes travel APART (spec#328): Def is the authored body the host validates
		// and fills, WireDef is the value the plugin's `InputDef` names. The schema's own naming
		// gives the authored twin (`#Vm` beside `#VmValue`), so the fill follows the declaration
		// rather than resolving a wire union against an authored document.
		authored := "#" + authoredDefName(parts[1])
		gate := spec.KindGate{Def: def, Source: joined}
		if authored != def && strings.Contains(joined, authored+":") {
			gate.Def, gate.WireDef = authored, def
		}
		t.KindGates[parts[1]] = gate
	}
	pluginSchemas.mu.Unlock()
	// Parse-time pre-scan declarations (a project plugin's kind/substrate word recognized before
	// its out-of-process provider connects — recognizedDeploySubstrate; the kind-word analogue is
	// this same declaredKind loop below, now consumed as the spec.Threaded.Kinds DATA snapshot
	// rather than through a dedicated recognizedKind() function).
	declaredDeployMu.RLock()
	for k := range declaredKind {
		t.Kinds[k] = true
	}
	for k := range declaredDeploySubstrate {
		t.DeploySubstrates[k] = true
	}
	declaredDeployMu.RUnlock()
	for k := range t.Kinds {
		if externalKindMayNestMembers(k) {
			t.StructuralKinds[k] = true
		}
	}
	for k := range t.DeploySubstrates {
		if externalKindMayNestMembers(k) {
			t.StructuralKinds[k] = true
		}
	}
	// The DECLARED GATES: each recognized kind word's served CUE, so a loader-side fill resolves
	// a plugin-owned body through the schema the SERVING plugin shipped (sdk 0.2026319.104).
	t.KindGates = pluginSchemas.kindGates(t.Kinds)
	// The traits of each kind go with the snapshot. A kind without traits has no entry.
	for k := range t.Kinds {
		if tr := deployTraitsFor(k); tr != nil {
			t.DeployTraits[k] = tr
		}
	}
	for k := range t.DeploySubstrates {
		if tr := deployTraitsFor(k); tr != nil {
			t.DeployTraits[k] = tr
		}
	}
	// The kinds of deployment that a plugin outside this binary serves.
	for w := range t.DeploySubstrates {
		if isExternalDeploySubstrate(w) {
			t.ExternalDeploySubstrates[w] = true
		}
	}
	// The declared fields of each structural kind, so a field that is named like a kind stays a field. A kind
	// without a registered schema has no entry.
	for k := range t.StructuralKinds {
		fields := registeredInputDefFields(k)
		if fields == nil {
			continue
		}
		t.StructuralDeclaredFields[k] = fields
	}
	// Cutover C task 1 (the SUBSTRATE parse-guard feed — the sdk #225/#221 channel): snapshot
	// each deploy-substrate word's REGISTERED input-schema body FIELD names
	// (t.DeployDeclaredFields) — the #Deploy-schema twin of the structural feed above, same
	// registry, same fallback semantics. The sdk parse consults it to keep a substrate body's
	// DECLARED fields as data even when the field's VALUE SHAPE would classify as an
	// in-substrate member (the pod body's `iterate:` carrying the `agent:` kind-word key —
	// the canonical ADE-iterate-bed regression): a declared field's value is NEVER looked
	// inside. A substrate word with no registered input def is left absent — the plain
	// value-shape scan falls back unchanged.
	for k := range t.DeploySubstrates {
		fields := registeredInputDefFields(k)
		if fields == nil {
			continue
		}
		t.DeployDeclaredFields[k] = fields
	}
	return t
}

// registeredInputDefFields returns the field names of a kind's registered schema, or nil when it has none.
func registeredInputDefFields(kind string) map[string]bool {
	pluginSchemas.mu.Lock()
	def, ok := pluginSchemas.inputDefs[provKey(ClassKind, kind)]
	unified := pluginSchemas.unified
	pluginSchemas.mu.Unlock()
	if !ok {
		return nil
	}
	d := unified.LookupPath(cue.ParsePath(def))
	if d.Err() != nil {
		return nil
	}
	it, err := d.Fields(cue.Optional(true), cue.Definitions(false))
	if err != nil {
		return nil
	}
	fields := map[string]bool{}
	for it.Next() {
		fields[it.Selector().Unquoted()] = true
	}
	return fields
}

// ErrNoCharlyYml is the sentinel wrapped by every "no charly.yml found in the project dir" load
// error. Callers that treat an absent project as EMPTY rather than a hard failure (the
// `charly box list …` read commands — an empty project has zero boxes, like `ls` in an empty dir)
// match it with errors.Is.
var ErrNoCharlyYml = errors.New("no charly.yml found in project directory")

// ResolveProjectRepo resolves a `--repo` spec through core's own Read-stage ref work (read_refs.go).
func ResolveProjectRepo(repoSpec string) (string, error) {
	return coreResolveProjectRepo(repoSpec)
}
