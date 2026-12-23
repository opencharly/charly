package main

import (
	"errors"

	"sort"
	"strings"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
)

// loader_threaded.go — the host side of the unified-config loader seam (P6/K1/#46). It holds the
// registered per-document PARSER (activeLoaderParser), the registered whole-project WALKER
// (activeProjectWalker), the registered per-node kind-decode MATERIALIZER (activeMaterializer,
// K1 unit 1), and builds the registry-derived kind-recognition snapshot (loaderThreaded) the
// parse/materialize consult instead of querying the provider registry directly (boundary law
// clause D). The seam CONTRACT types (spec.DocParser / spec.Threaded / spec.WalkSeams /
// spec.ProjectWalker / spec.MaterializeSeams / spec.Materializer) live in sdk/spec so neither the
// host nor the loader plugin imports the other — charly core imports NEITHER loaderkit NOR any
// other sdk mechanism kit; the WALK mechanism (loaderkit.Walk) and the per-node MATERIALIZE POLICY
// (loaderkit.Materialize) are reached exclusively through the compiled-in loader plugin's typed
// ProjectWalker / Materializer, resolved here. The ACTUAL registry resolve + provider dispatch a
// materialize pass performs (clause M) never leaves this file — it is threaded to the plugin via
// MaterializeSeams.DecodeEntity/BuildDeployEntity, exactly like WalkSeams' callbacks above.

// loaderThreaded builds the spec.Threaded snapshot: the recognized kind / deploy-substrate words
// (registered providers + parse-time pre-scan declarations), the kinds that may nest sub-entity
// members, and each plugin verb's scalar-sugar primary field. Computed fresh per parse pass:
// connectDeclaredKindPlugins runs before the document parse, so the registry is stable within a
// pass, and the re-entrant connect-then-reload re-snapshots.
// authoredDefName renders a kind word as the name of its AUTHORED twin, when the schema declares
// one: `vm` -> `Vm`, so a served source carrying `#VmValue` usually carries `#Vm` beside it. The
// convention is applied ONLY as a probe — the fill uses the authored def only when the source
// actually declares `#<Name>:` — so a kind with no twin keeps the def its capability DECLARED
// (`kubevirt` serves `#KubeVirtInput`, which is both its input and its only body def; there is no
// `#Kubevirt` and none is invented here).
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
	// KindGates: every kind word whose serving plugin DECLARED a gate, plus the UNION of every
	// plugin's served source — not each plugin's own text. The union is what makes a gate
	// COMPILE standalone: a served schema cites `schema.#…` defs that other units declare, and
	// the receiving process never sees the base, so the source it is handed must be the whole
	// composed set. Def names are per-word (`#VmValue` for `vm`, `#CandyValue` for `candy`), so
	// the union introduces no cross-plugin collision. The receiving process compiles base+source itself, so a body that moved into
	// a plugin is reachable from a loader-side helper or a plugin over the reverse channel, with
	// no registry query and no base fallback (D-SCH-1, D-SCH-3).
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
	// Member-nesting: any recognized kind/substrate externalKindMayNestMembers accepts (the
	// resource kinds pod/vm/… are handled by loaderkit's spec-vocab resourceKindSet directly).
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
	// K1-LOADER RELOCATION: snapshot each recognized kind/substrate word's DECLARED #DeployTraits
	// (the SAME deployTraitsFor the loader's per-node descent stamp, loaderkit.StampFleetDescents, calls) so the
	// venue-hop descent stamp reads DATA, never the registry. A word whose deployTraitsFor is nil
	// (a non-substrate kind, e.g. distro) is left absent — the DATA closure returns nil for
	// it, matching deployTraitsFor's nil-for-unrecognized-word semantics via DescentFromTraits(nil).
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
	// K1-LOADER RELOCATION: snapshot the EXACT set of words the host's registry-live
	// isExternalDeploySubstrate accepts, evaluated over every recognized substrate word (the
	// isExternalDeploySubstrate=true set is a subset of the recognized substrates, since it requires
	// recognizedDeploySubstrate). loaderkit.ValidateCheckBeds checks membership here instead of
	// reconstructing the resourceKindSet ∧ externalizedDeploySubstrates ∧ recognizedDeploySubstrate
	// decision — the byte-exact host predicate is threaded, never approximated.
	for w := range t.DeploySubstrates {
		if isExternalDeploySubstrate(w) {
			t.ExternalDeploySubstrates[w] = true
		}
	}
	// Cutover C task 0 (the parse-guard feed): snapshot each structural kind's REGISTERED
	// input-schema body FIELD names (t.StructuralDeclaredFields) from the process-wide
	// compiled plugin schema set — never a hand-maintained word list (R3). The loader's
	// in-body member scan consults it to keep a structural body's DECLARED fields as data
	// even when a field name collides with a kind word (a declared `iterate:` block
	// carrying the kind word `agent:`), so a body's kind-word keys are members EXCEPT
	// the kind's own declared fields. A word with no registered input def (schema not loaded — e.g. an external
	// structural plugin whose connect has not happened yet) is left absent: the
	// documented no-declared-schema fallback treats every kind-word key as a member.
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

// registeredInputDefFields snapshots ONE registered kind's input-schema body FIELD names
// from the process-wide compiled plugin schema set (the shared extraction primitive for the
// StructuralDeclaredFields and DeployDeclaredFields feeds — R3). Returns nil when the kind has
// no registered input def (schema not loaded — e.g. an external plugin whose connect has not
// happened yet): the caller leaves the map entry absent, the documented
// no-declared-schema fallback.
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

// -----------------------------------------------------------------------------
// The project LOAD-ENTRY forwards.
//
// These forwards live here because the ProjectLoader seam declared above is their owner: each is a
// one-or-two-line forward into it. They are deliberately NOT inlined into their ~40 call sites —
// that would GROW the kernel to make files disappear, the cosmetic-gaming pattern the residue
// ledger forbids. The parts that genuinely carry LOGIC live elsewhere: ResolveProjectRepo (the
// --repo clone-and-cache) and the candy-scan projection in candy/plugin-loader.
// -----------------------------------------------------------------------------

// ErrNoCharlyYml is the sentinel wrapped by every "no charly.yml found in the project dir" load
// error. Callers that treat an absent project as EMPTY rather than a hard failure (the
// `charly box list …` read commands — an empty project has zero boxes, like `ls` in an empty dir)
// match it with errors.Is.
var ErrNoCharlyYml = errors.New("no charly.yml found in project directory")

// ResolveProjectRepo resolves a `--repo` spec through core's own Read-stage ref work (read_refs.go).
func ResolveProjectRepo(repoSpec string) (string, error) {
	return coreResolveProjectRepo(repoSpec)
}
