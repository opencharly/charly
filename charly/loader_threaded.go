package main

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"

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

// activeLoaderParser is the registered config-front-end PARSE — the spec.DocParser of the
// compiled-in loader plugin (candy/plugin-loader), wired at registration (plugin_inproc.go). There
// is NO in-core fallback (K1 deleted loaderkit.DefaultParser): the compiled-in loader registers at
// init before the first load, so a nil parser means the loader plugin was not compiled in — a
// FATAL, never a silent fallback (requireLoaderParser).
var activeLoaderParser spec.DocParser

// requireLoaderParser returns the registered parser or FATALs with a clear message. Every parse
// site (the walk driver below + the box-validate node-form parse + the layers candy scan) goes
// through it, so a missing loader plugin fails loudly and identically everywhere.
func requireLoaderParser() spec.DocParser {
	if activeLoaderParser == nil {
		log.Fatal("no loader plugin registered — charly was built without candy/plugin-loader (the config front-end)")
	}
	return activeLoaderParser
}

// activeProjectWalker is the registered whole-project WALK — the spec.ProjectWalker of the
// compiled-in loader plugin (candy/plugin-loader), wired at registration (plugin_inproc.go). No
// in-core fallback, mirroring activeLoaderParser: a nil walker means the loader plugin was not
// compiled in — a FATAL, never a silent fallback (requireProjectWalker).
var activeProjectWalker spec.ProjectWalker

// requireProjectWalker returns the registered walker or FATALs with a clear message.
func requireProjectWalker() spec.ProjectWalker {
	if activeProjectWalker == nil {
		log.Fatal("no loader plugin registered — charly was built without candy/plugin-loader (the config front-end)")
	}
	return activeProjectWalker
}

// activeProjectLoader is the registered whole-project LOAD-ENTRY — the spec.ProjectLoader of the
// compiled-in loader plugin (candy/plugin-loader), wired at registration (plugin_inproc.go). It is
// how charly core loads its own charly.yml WITHOUT importing loaderkit (#55 loader-keystone): the
// host drives loaderkit.LoadUnified THROUGH this spec-typed seam, supplying the registry-/host-
// coupled legs as a hostLoaderExecutor. No in-core fallback, mirroring activeProjectWalker: a nil
// loader means the loader plugin was not compiled in — a FATAL, never a silent fallback
// (requireProjectLoader).
var activeProjectLoader spec.ProjectLoader

// requireProjectLoader returns the registered loader or FATALs with a clear message.
func requireProjectLoader() spec.ProjectLoader {
	if activeProjectLoader == nil {
		log.Fatal("no loader plugin registered — charly was built without candy/plugin-loader (the config front-end)")
	}
	return activeProjectLoader
}

// activeCandyScanner is the registered CANDY-SCAN — the spec.CandyScanner of the compiled-in
// loader plugin (candy/plugin-loader), wired at registration (plugin_inproc.go). No in-core
// fallback, mirroring activeProjectWalker: a nil scanner means the loader plugin was not compiled
// in — a FATAL, never a silent fallback (requireCandyScanner).
var activeCandyScanner spec.CandyScanner

// requireCandyScanner returns the registered scanner or FATALs with a clear message.
func requireCandyScanner() spec.CandyScanner {
	if activeCandyScanner == nil {
		log.Fatal("no loader plugin registered — charly was built without candy/plugin-loader (the config front-end)")
	}
	return activeCandyScanner
}

// candyVocab is the build VOCABULARY the candy-manifest shape guard consults — the distro/format
// name sets DERIVED at load time from the embedded build vocabulary (plus any project override),
// never a Go constant, so adding a distro or package format stays a vocabulary edit. It is the ONE
// piece of host state parseCandyYAML supplies to the parse mechanism, which lives in
// sdk/loaderkit + spec.CandyVocab (with the sets' own membership rule). The zero value fails the
// guard OPEN — no false positives — and an unregistered vocabulary clears the caches.
var candyVocab spec.CandyVocab

// RegisterBuildVocabulary derives the distro/format vocabulary from a DistroConfig and caches it for
// the duration of the process. Safe to call repeatedly; a nil config clears it.
func RegisterBuildVocabulary(dc *spec.DistroConfig) { candyVocab = spec.NewCandyVocab(dc) }

// parseCandyYAML is the candy-MANIFEST parse the two CandyScanner scan methods take as their
// parseManifest seam. It is a bare forward into the seam THIS file declares: the mechanism lives in
// sdk/loaderkit so a plugin driving its own scan can parse manifests itself, and charly/ may not
// import sdk/loaderkit (import purity), so core reaches it through the registered scanner. All core
// supplies is the two host-side values the mechanism takes as parameters — the registry-derived
// kind-recognition snapshot and the build vocabulary above. The parse also returns each word the
// manifest writes, with its line; core hands them through the seam and judges none of them.
//
// Clause B is NOT what keeps this here: the node-form branch's pn->buildCandy->pn decode trip is an
// identity across the whole 324-manifest corpus — 321 node-form manifests plus all 3 error paths,
// byte-identical — so the bootstrap-critical factory is never on this path.
// buildCandy/candyIsImage are the loaderkit parsed-node routing, reached through this seam;
// GENUINE clause-B consumers — the discovered-candy pre-check and foldCandyKind.
func parseCandyYAML(path string) (*spec.Candy, []spec.WordUse, error) {
	return requireCandyScanner().ParseCandyManifest(path, loaderThreaded(), candyVocab)
}

// hostWalkProject runs the kind-blind whole-project WALK via the registered loader plugin,
// returning its generic parse envelope. rootData is the (bootstrap-transformed) root charly.yml
// bytes; the seams are the REGISTRY-COUPLED host primitives the walk consults instead of the
// provider registry directly (boundary law clause D). This is the SOLE call site that reaches the
// loader plugin's WalkProject — charly core builds the seams from its own host functions but never
// imports sdk/loaderkit to drive the walk itself.
//
// RepoIdentity + the root-identity seed are DELIBERATELY left unset here: that logic (the
// import-namespace cycle-break) is pure fs/git/yaml — no registry coupling — so the loader plugin
// composes it ITSELF (sdk/spec.RepoIdentity / RootRepoIdentity, defaulted in
// candy/plugin-loader's WalkProject when the host leaves these zero) rather than charly core
// holding that logic just to thread a function value through a struct literal.
func hostWalkProject(dir string, rootData []byte) (spec.LoadedProject, error) {
	lp, err := requireProjectWalker().WalkProject(dir, rootData, "", hostWalkSeams())
	if err != nil {
		return lp, err
	}
	// The embedded default vocabulary is a MATERIALIZE input (ApplyEmbeddedDefaults merges it into
	// the tree), so its digest rides the envelope the materialized-tree cache keys on. Without it a
	// binary whose embedded charly.yml changed was served the previous vocabulary's cached tree
	// whenever the spec and sdk versions stayed put (measured: a parity golden failing only on a
	// warm cache).
	lp.EmbeddedDefaultsDigest = embeddedDefaultsDigest()
	// The document steps of the defaults chain (D-DEF-3): the local document's `default:` over each
	// project document's, written into the envelope so the cache keys on it (link_defaults.go).
	localPresent, err := linkDocumentDefaults(&lp)
	if err != nil {
		return lp, err
	}
	// The per-node steps of the defaults chain (D-DEF-3): every deploy node's fields resolved over
	// its node-level, `from:` origin, composed-candy and document defaults before any plugin sees
	// the node (link_defaults.go).
	if err := linkNodeDefaults(&lp, localPresent); err != nil {
		return lp, err
	}
	return lp, nil
}

// hostWalkSeams builds the spec.WalkSeams every registry-coupled walk-level entry point threads
// through: the whole-project walk (hostWalkProject, above) AND the standalone discover-only walk
// (ApplyDiscover, below) share this ONE construction (R3) rather than each re-deriving it.
//
// Only Boundary and Threaded are genuinely host-side (they touch the provider registry). The other
// three are one-line forwards into seams this file declares: ResolveRef's import-ref resolution
// mechanism lives in sdk/loaderkit alongside the fetch it drives, reached here through the loader
// plugin exactly like ResolveProjectRepo below.
func hostWalkSeams() spec.WalkSeams {
	return spec.WalkSeams{
		Parser: requireLoaderParser(),
		// Boundary: the depth-0 parse pre-scan + connect-declared-kind-plugins registry side effects
		// (prescanDeclaredPluginWords + connectDeclaredKindPlugins), run at the root file AND each
		// namespace root before that boundary's documents parse.
		Boundary: func(bdir string, data []byte) error {
			prescanDeclaredPluginWords(data, bdir)
			connectDeclaredKindPlugins(bdir)
			return nil
		},
		Threaded:   loaderThreaded,
		ResolveRef: coreCanonicalRef,
		GateDoc: func(label string, raw []byte) error {
			// `default` is the document's default directive (D-DEF-2): a top-level entity of that
			// name is read as the directive and fails later with a shape error. Refuse it here,
			// naming the reserved word, before the CUE gate (link_defaults.go).
			if err := checkReservedDefaultEntity(label, raw); err != nil {
				return err
			}
			return requireProjectLoader().ValidateNodeDocCUE(label, raw)
		},
	}
}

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

// activeMaterializer is the registered per-node kind-decode DISPATCH POLICY — the spec.Materializer
// of the compiled-in loader plugin (candy/plugin-loader), wired at registration (plugin_inproc.go).
// No in-core fallback, mirroring activeProjectWalker: a nil materializer means the loader plugin
// was not compiled in — a FATAL, never a silent fallback (requireMaterializer). K1 unit 1.
var activeMaterializer spec.Materializer

// requireMaterializer returns the registered materializer or FATALs with a clear message.
func requireMaterializer() spec.Materializer {
	if activeMaterializer == nil {
		log.Fatal("no loader plugin registered — charly was built without candy/plugin-loader (the config front-end)")
	}
	return activeMaterializer
}

// hostMaterializeSeams builds the MaterializeSeams the registered Materializer plugin calls back
// into for the actually registry-coupled dispatch: resolving a parsed node's discriminator against
// the provider registry and invoking the resolved Provider (clause M — provider_registry.go /
// provider_kind_invoke.go are the TRUE mechanism; this file never redefines it, only threads it
// through the seam, exactly like hostWalkProject's Boundary/ResolveRef/GateDoc callbacks above).
func hostMaterializeSeams() spec.MaterializeSeams {
	return spec.MaterializeSeams{
		DecodeEntity:             decodeEntityViaRegistry,
		BuildDeployEntity:        buildDeployEntityViaRegistry,
		InKindConnectPass:        inKindConnectPass,
		DeclaredKindConnectError: declaredKindConnectError,
	}
}

// decodeEntityViaRegistry implements spec.MaterializeSeams.DecodeEntity: resolves pn's
// discriminator against the provider registry and, if found, dispatches via the SAME runPluginKind
// the in-core materialize dispatch uses (provider_kind_invoke.go — the TRUE clause-M mechanism).
// Threads pn straight into the dispatch: no genericNode reconstruction on this path; runPluginKind's
// own tree-assembly calls (buildDeployNode/assembleEntityBody/…) route through the ProjectLoader
// seam on pn directly, and genericNode survives ONLY where foldCandyKind needs it for the
// bootstrap-critical candyIsImage/buildCandy routing. found=false (no error) means no provider
// resolves pn.Disc; the registered Materializer plugin applies its own not-found policy from there.
func decodeEntityViaRegistry(pn spec.ParsedNode, acc *spec.MaterializedProject) (bool, error) {
	prov, ok := providerRegistry.ResolveKind(pn.Disc)
	if !ok {
		return false, nil
	}
	return true, runPluginKind(prov, pn, acc)
}

// buildDeployEntityViaRegistry implements spec.MaterializeSeams.BuildDeployEntity: the fallback for
// a recognized-but-not-yet-connected external deploy substrate word — the materialize dispatch's
// recognizedDeploySubstrate branch, served by sdk/loaderkit.BuildDeployNodeInto, reached through the
// ProjectLoader seam with pn threaded straight through (no genericNode reconstruction).
func buildDeployEntityViaRegistry(pn spec.ParsedNode, acc *spec.MaterializedProject) error {
	return requireProjectLoader().BuildDeployNodeInto(pn, loaderThreaded(), acc)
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

// noCharlyYmlErr is the ONE construction of the absent-project load error, wrapping ErrNoCharlyYml
// for errors.Is.
func noCharlyYmlErr(dir string) error {
	return fmt.Errorf("no charly.yml found in %s (run `charly box new project .` to scaffold one): %w", dir, ErrNoCharlyYml)
}

// LoadUnified drives the whole-project load through the registered spec.ProjectLoader seam. The host
// passes its own hostLoaderExecutor{} (the typed spec.LoaderExecutor reaching each registry-/
// host-coupled load step by calling the host function DIRECTLY — zero marshal, a compiled-in TYPED
// placement pays no envelope tax); the COMPILED-IN candy/plugin-loader implements spec.ProjectLoader
// and internally runs loaderkit.LoadUnified. The seam is registered at init (before main), so the
// host resolves it before loading its own charly.yml — no bootstrap cycle. charly core holds only
// the seam interface + the host executor legs; the kind-blind orchestration (bootstrap phase, schema
// gates, walk, materialize, venue flatten, member fold, descent stamp, the validation chain) lives
// in loaderkit, driven by the plugin.
func LoadUnified(dir string) (*spec.UnifiedFile, bool, error) {
	loadUnifiedCalls.Add(1)
	digest := projectDigestForDir(dir)
	if digest != "" {
		setActiveProjectDigest(digest)
	}
	uf, present, err := requireProjectLoader().LoadUnified(dir, hostLoaderExecutor{})
	if err == nil && present && uf != nil && digest != "" {
		recordProjectNodes(digest, projectNodeIdentities(uf))
		recordProjectDeployKinds(digest, projectDeployKinds(uf))
		if abs, aerr := filepath.Abs(dir); aerr == nil {
			recordProjectRoot(digest, abs)
		} else {
			recordProjectRoot(digest, dir)
		}
	}
	return uf, present, err
}

// loadUnifiedCalls counts this process's full project loads. Each one walks and materializes the
// whole project, so the count is the load-path cost a test can bound (opencharly/charly#1024).
var loadUnifiedCalls atomic.Int64

// LoadConfig reads charly.yml and returns the spec.Config (defaults + boxes) projection. Mode purity
// preserved: this reads the PROJECT charly.yml only and never merges the per-host charly.yml overlay.
// Deploy-mode commands must call LoadDeployConfig + MergeDeployOntoMetadata explicitly.
func LoadConfig(dir string) (*spec.Config, error) {
	p, err := loadProject(dir)
	if err != nil {
		return nil, err
	}
	return p.config()
}

// LoadBuildConfigForBox loads the distro, builder and init vocabularies for the project at dir, via
// the same unified load. The init section is optional: a project without one yields a nil
// *spec.InitConfig (no init system, no entrypoint beyond the base image default). The projections
// themselves live in loaderkit (the ONE home charly core and candy/plugin-build both call, R3);
// charly supplies its in-proc registry OpResolve callbacks for the opaque distro/init bodies, while
// the builder bodies decode purely.
func LoadBuildConfigForBox(dir string) (*spec.DistroConfig, *spec.BuilderConfig, *spec.InitConfig, error) {
	uf, present, err := LoadUnified(dir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("loading charly.yml: %w", err)
	}
	if !present {
		return nil, nil, nil, noCharlyYmlErr(dir)
	}
	return spec.ProjectDistroConfig(uf, resolveDistroViaPlugin),
		spec.ProjectBuilderConfig(uf),
		spec.ProjectInitConfig(uf, resolveInitConfigViaPlugin), nil
}

// LoadDefaultBuildConfig is retained as the single-argument alias of the above.
func LoadDefaultBuildConfig(dir string) (*spec.DistroConfig, *spec.BuilderConfig, *spec.InitConfig, error) {
	return LoadBuildConfigForBox(dir)
}

// ResolveProjectRepo resolves a `--repo` spec through core's own Read-stage ref work (read_refs.go).
func ResolveProjectRepo(repoSpec string) (string, error) {
	return coreResolveProjectRepo(repoSpec)
}

// ApplyDiscover walks every flat scan spec on uf.Discover and registers each entity it finds. Each
// spec scans its path for directories containing that spec's manifest; every discovered manifest is
// routed by SHAPE, and an explicit map entry always wins over a discovered one. scanRoot resolution
// is relative to rootDir (the dir containing charly.yml).
//
// The WALK+PARSE half (find directories, read + classify + gate + parse each manifest's documents)
// is loaderkit.RunDiscover, reached through the seam this file declares — the SAME mechanism the
// whole-project walk's own depth-0 discover pass drives internally, reused rather than duplicated.
// Only the registry-coupled MATERIALIZE fold (foldDiscoveredManifests, materialize.go — shared with
// the walk's discovered-manifest step via the FoldDiscoveredManifests seam, R3) is host-side.
func ApplyDiscover(uf *spec.UnifiedFile, rootDir string) error {
	dms, err := requireProjectLoader().RunDiscover(rootDir, uf.Discover, hostWalkSeams())
	if err != nil {
		return err
	}
	// A discovered candy/box's `default:` is a linker input consumed by the deploys that compose it
	// during the main load; strip it before the closed value gate (link_defaults.go).
	if err := stripDiscoveredCandyDefaults(dms); err != nil {
		return err
	}
	return foldDiscoveredManifests(dms, uf)
}

// projectCandiesScanned scans or synthesizes a candy per entry in uf.Candy, into its pre-completion,
// pre-finalize spec.ScannedCandy form. Entries with `from:` go through the registered CandyScanner
// seam so directory-based candies behave identically; inline entries synthesize from the embedded
// CandyYAML and take their DECLARING FILE's directory as SourceDir — rootDir here, or the namespace
// sub-file's dir when one declares them (see ScanInlineCandy's own contract).
func projectCandiesScanned(uf *spec.UnifiedFile, rootDir string) (map[string]spec.ScannedCandy, error) {
	return requireCandyScanner().ProjectCandiesScanned(uf, rootDir, parseCandyYAML)
}
