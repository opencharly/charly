package main

// plugin_prescan.go — the EXTERNAL-deploy-substrate parse pre-scan.
//
// An external (out-of-tree) deploy provider's reserved word (e.g. `exampledeploy`)
// is only registered in providerRegistry AFTER loadProjectPlugins builds + connects
// the plugin — which happens only AFTER LoadConfig parses the project charly.yml.
// But a `disposable: true` check bed (or any deploy) may use that word as its
// SUBSTRATE discriminator (`check-foo: { exampledeploy: {…} }`), which the node-form
// parser must recognize at LOAD time, before the provider connects. Chicken-and-egg.
//
// The fix (the lightweight declaration pre-scan): before the root entity nodes are
// normalized (the walk's Boundary seam — loaderkit.Walk calls this at the root file AND
// each namespace root, before that boundary's documents parse), cheaply read each
// discovered candy's `plugin:` DECLARATION and register the DEPLOY words it declares
// as recognized substrate discriminators. This needs only the WORD + its class — no
// provider instance, no build, no connect (the real provider still connects later at
// loadProjectPlugins and dispatches the actual Add). The parse hooks
// (classifyDisc / isResourceDisc / validateCheckBeds) consult
// recognizedDeploySubstrate, which is satisfied by EITHER a connected provider OR a
// pre-scanned declaration.
//
// The scan is purely ADDITIVE and best-effort: it only widens the set of recognized
// substrate words and never changes any existing classification, so a project with
// no external deploy substrate is unaffected (the byte-gate skips every non-plugin
// candy before any YAML parse).

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/opencharly/spec/loader"
	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

// declaredDeploySubstrates holds the external DEPLOY-provider words a project's
// candy `plugin:` declarations name, learned by the pre-scan before the provider
// connects. Process-wide + additive: recognizing a superset of substrate words is
// harmless (an unconnected word that reaches dispatch fails loudly at ResolveDeploy),
// and the common no-external-substrate project never adds an entry.
var (
	declaredDeployMu        sync.RWMutex
	declaredDeploySubstrate = map[string]bool{}
	// declaredExternalVerb holds the external (out-of-tree) VERB words a project's candy
	// plugin declarations name — learned POST-SCAN by registerExternalVerbsFromCandies
	// (called at Validate), NOT by the parse-time prescan: a @github-composed plugin candy
	// is fetched DURING the scan, after the prescan, so only the scanned candy map sees its
	// `verb:<word>` declaration. Lets a build-context `run:` plugin verb step validate as
	// build-emit-capable WITHOUT building+connecting the plugin (standalone `charly box
	// validate`). Additive, best-effort, no-false-negatives: an over-broad recognition is
	// harmless — a verb that turns out non-build-emit-capable fails loudly at build via
	// candy/plugin-build's plugin-verb ops.OpEmit (InvokeProvider) empty-fragment guard. Shares declaredDeployMu (the one lock).
	declaredExternalVerb = map[string]bool{}
	// declaredExternalStep holds the external (out-of-tree) STEP words a project's candy plugin
	// declarations name — learned POST-SCAN alongside the verbs (registerExternalVerbsFromCandies),
	// so a `run: plugin: <step-word>` step (a class:step plugin — F3's external step KIND) validates
	// as a DEPLOY-capable act in standalone `charly box validate` WITHOUT connecting the plugin
	// (hostBuildConstructStep lowers it to an externalStep at deploy). Same additive/best-effort contract as
	// declaredExternalVerb; shares declaredDeployMu.
	declaredExternalStep = map[string]bool{}
	// declaredExternalCommand holds the external (out-of-tree) COMMAND words a project's candy
	// plugin declarations name — learned by the SAME byte-gated prescan, but consumed EARLY
	// (in main, before kong.Parse) so an external command plugin's CLI word reaches the Kong
	// grammar before the provider is connected. Keyed by the capability IDENTITY
	// (providerKey) → the command's PARENT ("" for a top-level command, e.g. "box" for
	// `charly box generate`), because a nested command and its top-level same-word twin are
	// distinct capabilities and the grammar must nest each correctly. The connect is LAZY:
	// only when the user actually invokes `charly <word>` does dispatchExternalCommand
	// build+connect the plugin (collectExternalCommandPlugins builds a grammar holder from
	// the prescanned word; the dispatch entry carries the word + parent and lazy-connects).
	// Additive/best-effort: a project with no command plugins registers nothing, so the
	// grammar is byte-for-byte unchanged. Shares declaredDeployMu (the one lock).
	declaredExternalCommand = map[string]string{}
	// declaredKind holds the external (out-of-tree) KIND words a project's candy plugin
	// declarations name — learned by the SAME byte-gated prescan (F4). It lets the loader
	// RECOGNIZE a `kind: <plugin-word>` discriminator at PARSE time (classifyDisc) before the
	// serving plugin connects — the kind analogue of declaredDeploySubstrate. The serving
	// plugin is connected by a depth-0 pre-pass (connectDeclaredKindPlugins) so
	// the materialize dispatch (runPluginKind) can decode the body. Shares declaredDeployMu (the one
	// lock); empty for a project with no external kind plugins.
	declaredKind = map[string]bool{}
	// declaredKindAttempted records each (kind word, boundary dir) pair the connect pass has
	// already tried in this process, so a word that cannot connect from that dir is not retried at
	// every later walk boundary. Each retry costs a full project load of that dir; without this
	// record one unconnectable word cost 106 of 110 loads of a single `charly config`
	// (opencharly/charly#1340). The key carries the DIR because the
	// connect scans that dir's own candy map: a word unreachable from one project may still connect
	// from an imported project that composes its plugin. Shares declaredDeployMu (the one lock).
	declaredKindAttempted = map[kindConnectAttempt]bool{}
)

// kindConnectAttempt is one (declared kind word, absolute boundary dir) the connect pass has tried.
type kindConnectAttempt struct{ word, dir string }

// recognizedStructuralKind reports whether `word` resolves to a CONNECTED provider that decodes a
// STRUCTURAL entity (F5) — a plugin kind whose ops.OpLoad reply is a spec.Deploy member tree the host
// folds into uf.Deploy. Precisely EXCLUDES FLAT plugin kinds and the tier-1 kinds (distro/builder/
// init/target/agent/module/sidecar/package-group), which are registered providers but NOT structural.
func recognizedStructuralKind(word string) bool {
	prov, ok := providerRegistry.ResolveKind(word)
	if !ok {
		return false
	}
	sc, ok := prov.(spec.StructuralKindCarrier)
	return ok && sc.IsStructuralKind()
}

// isDeclaredExternalKind reports whether `word` is a pre-scan-DECLARED external plugin kind (an F4/F5
// plugin candy's `kind:<word>` declaration) whose out-of-process provider may not be connected yet.
// This set is external-only — a core kind is never declared via a plugin manifest.
func isDeclaredExternalKind(word string) bool {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredKind[word]
}

// externalKindMayNestMembers reports whether a node whose discriminator is `word` may nest
// sub-ENTITY (resource-member) children at PARSE time because `word` is an EXTERNAL STRUCTURAL plugin
// kind (F5 authored-member input-threading). It admits ONLY a connected STRUCTURAL kind — a FLAT
// plugin kind and every non-structural CORE kind (candy/distro/…) stay guarded (the loader parse's
// resourceKindSet check covers the core DEPLOY kinds). During the depth-0 connect pre-pass a declared
// external kind may not be connected yet (structural-ness unknown), so it is admitted THERE and the
// definitive decision is deferred to runPluginKind once connected: a STRUCTURAL kind reconstructs the
// authored members; a FLAT kind hard-errors on member children (never a silent drop). Mirrors
// recognizedDeploySubstrate's "declared-before-connected" leniency.
func externalKindMayNestMembers(word string) bool {
	if recognizedStructuralKind(word) {
		return true
	}
	// A DECLARED external kind may nest members whether or not its provider is connected
	// yet — inside the connect pre-pass (provider not built), AND outside it when the
	// provider FAILED to build/connect (a degraded environment: a fetched remote repo
	// loaded in a minimal container with no Go toolchain). Both cases defer the
	// member-nesting decision to the materialize dispatch, which decodes via the connected
	// provider or gracefully warn-skips when it never connected. Gating this on
	// inKindConnectPass would hard-error the member-nesting parse (node_parse.go) before
	// the normalizer's graceful skip could run — the box.list.boxes-on-a-fetched-repo
	// failure (a structural `examplestructkind` bed with a `local` member, plugin unbuilt).
	return isDeclaredExternalKind(word)
}

// registerDeclaredKind records one declared external kind word (F4).
func registerDeclaredKind(word string) {
	if word == "" {
		return
	}
	declaredDeployMu.Lock()
	declaredKind[word] = true
	declaredDeployMu.Unlock()
}

// declaredKindWords returns a snapshot of the pre-scanned external kind words — the set the
// depth-0 connect pre-pass (connectDeclaredKindPlugins) builds + connects so a flat external
// kind body decodes via runPluginKind. A copy under the shared lock.
func declaredKindWords() []string {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	out := make([]string, 0, len(declaredKind))
	for w := range declaredKind {
		out = append(out, w)
	}
	return out
}

// inKindConnectPassFlag guards connectDeclaredKindPlugins against re-entrancy: connecting an
// external kind plugin must load the project (LoadConfig / ScanAllCandy → LoadUnified), which
// re-loads the SAME root that CONTAINS the `kind: <plugin-word>` node. When set, the nested load's
// connect pre-pass is a no-op AND the materialize dispatch DEFERS (skips) an unconnected kind node, so the
// nested load succeeds and the OUTER pass then has the providers registered. The loader is
// single-threaded per load; the flag rides declaredDeployMu for safety.
var inKindConnectPassFlag bool

// declaredKindConnectErr retains the actual host build/connect failure for a
// declared external kind. The normalizer still permits read-only discovery of
// unrelated nodes, but its mandatory warning must carry the actionable cause.
var declaredKindConnectErr = map[string]error{}

func inKindConnectPass() bool {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return inKindConnectPassFlag
}

func setKindConnectPass(v bool) {
	declaredDeployMu.Lock()
	inKindConnectPassFlag = v
	declaredDeployMu.Unlock()
}

func declaredKindConnectError(word string) error {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredKindConnectErr[word]
}

func recordDeclaredKindConnectError(need map[string]struct{}, err error) {
	declaredDeployMu.Lock()
	defer declaredDeployMu.Unlock()
	for word := range need {
		declaredKindConnectErr[word] = err
	}
}

// finalizeDeclaredKindConnections clears a retained cause only after the exact
// declared word has registered. A later namespace boundary can legitimately
// scan no matching plugin candy and make loadProjectPlugins return nil; that is
// not a successful connection and must never erase the earlier causal error.
func finalizeDeclaredKindConnections(need map[string]struct{}) {
	declaredDeployMu.Lock()
	defer declaredDeployMu.Unlock()
	for word := range need {
		if _, connected := providerRegistry.ResolveKind(word); connected {
			delete(declaredKindConnectErr, word)
			continue
		}
		if _, recorded := declaredKindConnectErr[word]; !recorded {
			declaredKindConnectErr[word] = fmt.Errorf("declared kind provider %q did not register during load", word)
		}
	}
}

// claimKindConnects returns the declared kind words the connect pass must try from dir: those
// not yet connected and not already tried from this dir in this process. It records each returned
// (word, dir) as tried before the connect runs, so a word whose connect returns without registering
// is attempted once per boundary dir, not once per walk boundary (opencharly/charly#1340).
func claimKindConnects(dir string, declared []string, connected func(string) bool) map[string]struct{} {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// The connected check runs before the lock: it resolves through the provider registry, which
	// must never be entered while declaredDeployMu is held.
	unconnected := make([]string, 0, len(declared))
	for _, w := range declared {
		if !connected(w) {
			unconnected = append(unconnected, w)
		}
	}
	need := map[string]struct{}{}
	declaredDeployMu.Lock()
	defer declaredDeployMu.Unlock()
	for _, w := range unconnected {
		key := kindConnectAttempt{word: w, dir: dir}
		if declaredKindAttempted[key] {
			continue
		}
		declaredKindAttempted[key] = true
		need[w] = struct{}{}
	}
	return need
}

// connectDeclaredKindPlugins host-builds + connects the out-of-process plugins serving the
// project's declared external KIND words (F4), so a `kind: <plugin-word>` entity decodes via
// runPluginKind during load. Called at the walk's Boundary seam AFTER the prescan and BEFORE the
// host materialize (loaderkit.MaterializeLoadedProject, #48) decodes/folds the entity nodes.
// The connect loads the boundary dir's project once (loadProject → LoadUnified, shared by its config
// and projectLoad.scanCandies, which fetches @github kind candies too), so it is
// GUARDED by inKindConnectPass — the nested load skips this pre-pass and DEFERS its kind nodes
// (the materialize dispatch), so the scan succeeds; this OUTER pass then has the providers registered.
// Best-effort + idempotent: a project with no external kind plugins (or one whose kinds are
// already connected — compiled-in / prior-loaded) does zero work; a connect FAILURE leaves the
// kind unconnected, and the materialize dispatch then WARN-SKIPS its nodes (a loud stderr warning + a
// drop, never a silent drop nor a hard load error — so read-only commands still work in a
// degraded environment; a command that USES the kind fails loudly at that point).
func connectDeclaredKindPlugins(dir string) {
	if inKindConnectPass() {
		return // nested load inside an outer connect — the outer pass owns the connect
	}
	need := claimKindConnects(dir, declaredKindWords(), func(w string) bool {
		_, ok := providerRegistry.ResolveKind(w)
		return ok
	})
	if len(need) == 0 {
		return
	}
	setKindConnectPass(true)
	defer setKindConnectPass(false)
	if err := connectDeclaredKindsFromProject(dir, need); err != nil {
		recordDeclaredKindConnectError(need, err)
	}
	// The BAKED leg. A kind word an IMAGE ships has no candy in the project's closure —
	// discoverBakedPluginWords records it in bakedPluginBinaries from the plugin's own .providers
	// manifest beside the binary — and connectDeclaredKindsFromProject iterates the project's
	// SCANNED candy map, so it can never reach one. Without this leg the pre-pass recorded
	// "declared kind provider %q did not register during load" for a plugin the image already
	// serves, and the materialize dispatch then warn-SKIPPED a perfectly valid entity
	// (opencharly/charly#1006). connectBakedPlugin is the host's existing baked-first connect leg
	// — the one connectPluginByWordRef opens with — so this adds no second mechanism, and running
	// it after the project leg keeps the project's own source winning when it has one.
	for w := range need {
		connectBakedPlugin(ClassKind, w, "")
	}
	finalizeDeclaredKindConnections(need)
}

// connectDeclaredKindsFromProject is the PROJECT-SCANNED leg of connectDeclaredKindPlugins: it
// loads the project and connects the plugin candies whose manifests declare one of `need`'s kind
// words. Split out (R2) so the caller can run the BAKED leg after it whether or not this one fails
// — a project whose own config cannot be loaded must not also deny a baked plugin its connect.
// Each failure keeps its own causal message, which recordDeclaredKindConnectError retains for the
// warn-skip that names it.
func connectDeclaredKindsFromProject(dir string, need map[string]struct{}) error {
	proj, err := loadProject(dir)
	if err != nil {
		return fmt.Errorf("load project configuration: %w", err)
	}
	cfg, err := proj.config()
	if err != nil {
		return fmt.Errorf("load project configuration: %w", err)
	}
	candyMap, err := proj.scanCandies(cfg, spec.ResolveOpts{})
	if err != nil {
		return fmt.Errorf("scan project candies: %w", err)
	}
	return loadProjectPlugins(context.Background(), candyMap, need)
}

// recognizedDeploySubstrate reports whether word names a deploy substrate the
// loader may treat as an entity discriminator: EITHER a connected deploy provider
// (built-in or already-loaded external) OR a pre-scanned declaration. The single
// predicate the four parse hooks share (R3).
func recognizedDeploySubstrate(word string) bool {
	if _, ok := providerRegistry.ResolveDeploy(word); ok {
		return true
	}
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredDeploySubstrate[word]
}

// isExternalDeploySubstrate reports whether target names an EXTERNAL (out-of-process)
// deploy substrate served over the E3b reverse channel. Two cases:
//
//   - A NON-kind word (e.g. exampledeploy, not in resourceKindSet) is external iff
//     recognized — a connected provider OR a pre-scanned declaration.
//   - A CUE-kind substrate word (pod/vm/kubernetes/local/kindcluster/kubevirt ∈ resourceKindSet) is
//     external iff it has been MIGRATED to an external plugin (externalizedDeploySubstrates,
//     F1) AND a plugin declaring it is recognized. A still-builtin substrate kind is NOT
//     external — its in-proc DeployTargetProvider serves it. (The targetless deploy group
//     is not in the set since the group-kind removal, Cutover C task 1.)
//
// A true result makes the bed runner treat the deploy like a kind:local deploy (no
// image build, no config/start, deploy-del teardown). This classification is keyed on
// the ROOT deploy node: a bed whose ROOT deploy node is a POD with NESTED target:local
// children — its pod root is NOT externalized (returns false → normal image-build +
// charly start), while each nested external child resolves to the external plugin
// through its own per-child ResolveTarget dispatch, not this root classifier.
func isExternalDeploySubstrate(target string) bool {
	if target == "" {
		return false
	}
	if spec.ResourceKindSet()[target] {
		return externalizedDeploySubstrates[target] && recognizedDeploySubstrate(target)
	}
	return recognizedDeploySubstrate(target)
}

// registerDeclaredDeploySubstrate records one declared external deploy word.
func registerDeclaredDeploySubstrate(word string) {
	if word == "" {
		return
	}
	declaredDeployMu.Lock()
	declaredDeploySubstrate[word] = true
	declaredDeployMu.Unlock()
}

// isDeclaredExternalVerb reports whether word was registered as an external verb a
// plugin candy declares (registerExternalVerbsFromCandies, post-scan) — used by
// opActsInBuildDeploy ONLY when the verb does NOT resolve in the registry (standalone
// `charly box validate`, where external plugins are not connected). A CONNECTED verb
// (builtin always, or an external connected via the build-time connect seam) is
// classified by its provider type, not this map.
func isDeclaredExternalVerb(word string) bool {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredExternalVerb[word]
}

// registerDeclaredExternalVerb records one declared external verb word.
func registerDeclaredExternalVerb(word string) {
	if word == "" {
		return
	}
	declaredDeployMu.Lock()
	declaredExternalVerb[word] = true
	declaredDeployMu.Unlock()
}

// isDeclaredExternalStep reports whether word was registered as an external STEP a plugin candy
// declares — used by opActsInBuildDeploy when the step word does NOT resolve in the registry
// (standalone `charly box validate`, plugins not connected). A `run: plugin: <step-word>` lowers
// to an externalStep at deploy (F3), so it is a real DEPLOY act.
func isDeclaredExternalStep(word string) bool {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredExternalStep[word]
}

// registerDeclaredExternalStep records one declared external step word.
func registerDeclaredExternalStep(word string) {
	if word == "" {
		return
	}
	declaredDeployMu.Lock()
	declaredExternalStep[word] = true
	declaredDeployMu.Unlock()
}

// registerDeclaredExternalCommand records one declared external command word with its
// PARENT ("" for a top-level command; e.g. "box" for `charly box generate`), keyed by the
// capability identity so a nested command and its top-level same-word twin coexist.
func registerDeclaredExternalCommand(word, parent string) {
	if word == "" {
		return
	}
	declaredDeployMu.Lock()
	declaredExternalCommand[providerKey(ClassCommand, word, parent)] = parent
	declaredDeployMu.Unlock()
}

// declaredExternalCommandIdentities returns a snapshot of the prescanned external command
// capability identities → their parent — the grammar holders collectExternalCommandPlugins
// builds before any provider is connected, so `charly <word>` (and `charly <parent> <word>`)
// parses; the connect is deferred to dispatch.
func declaredExternalCommandIdentities() map[string]string {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	out := make(map[string]string, len(declaredExternalCommand))
	for k, parent := range declaredExternalCommand {
		out[k] = parent
	}
	return out
}

// `charly box validate` registers the external VERB/STEP words a plugin candy declares from the
// project's own envelope: candy/plugin-box reads the three fields (CandyView.IsPlugin /
// PluginSource / PluginProviders) and sends the capability strings to
// hostBuildValidateWordSets (validate_project_host.go). The registration stays kernel: it mutates
// the provider registry.

// prescanDeclaredPluginWords reads the project root's `discover:` and `import:` directives
// from rootData (leniently — ignoring everything else), walks each discovered manifest dir
// AND each imported project, and registers every external DEPLOY/COMMAND/KIND word (and
// scalar-sugar primary) a candy's `plugin:` block declares. baseDir anchors relative
// discover paths and import refs. Best-effort: any I/O or parse error on a single file is
// skipped, never fatal — a malformed candy must not break `charly status` /
// `charly box validate` repo-wide.
func prescanDeclaredPluginWords(rootData []byte, baseDir string) {
	// allData accumulates the bytes the REMOTE leg scans for @github refs: the root file, its
	// own discover tree, and — through the import leg — every imported project's manifest and
	// its own discover tree, because a plugin pinned in ANY of those manifests needs its ref
	// fetched exactly like one pinned in the root file.
	allData := rootData
	prescanDeclaredReleases(rootData, baseDir)
	prescanDiscoveredPluginManifests(rootData, baseDir, &allData)
	// visited is seeded with the ROOT project directory: the root's own manifest and discover
	// tree were just walked, so an import that points back at the root is a REVISIT.
	visited := map[string]bool{absPrescanDir(baseDir): true}
	prescanImportedProjectEntries(rootData, baseDir, &allData, visited)
	prescanRemotePluginManifests(allData, baseDir)
}

// prescanDeclaredReleases registers the words of the plugins one manifest declares in `plugin:`
// (D-PLUG-4), read from each declared release. An entry without a release is skipped: the words
// come from the release a declaration names, never from a default branch. The loader's candy scan
// verifies each release's digest (D-REF-3). Best-effort, like the rest of the pre-scan.
func prescanDeclaredReleases(data []byte, baseDir string) {
	if !bytes.Contains(data, []byte("plugin:")) || builtinOnlyInvocation() {
		return
	}
	var doc struct {
		Plugin map[string]yaml.Node `yaml:"plugin"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return
	}
	for name, node := range doc.Plugin {
		var p spec.PluginRef
		if err := node.Decode(&p); err != nil || p.Repo == "" || p.Release == "" {
			continue
		}
		repoPath, _ := spec.NormalizeRepoSpec(string(p.Repo))
		ref := repoPath + ":" + string(p.Release)
		cachePath, err := resolveRemotePluginRepo(ref, baseDir)
		if err != nil {
			continue
		}
		prescanPluginManifest(filepath.Join(cachePath, "candy", name, spec.UnifiedFileName))
	}
}

// prescanDiscoveredPluginManifests is the ONE `discover:` walk — the root file's own tree and
// every imported project's tree drive it (R2), so both see the same manifest recognition and the
// same per-class registration. It reads each discovered manifest once, registers the external
// words it declares, and appends its bytes to allData for the remote ref leg (a plugin pinned in
// a discovered candy's require:/candy: list — e.g. the charly meta-candy pinning the example
// plugins — must be fetched exactly like one pinned in the root file). Best-effort: an
// undeclarable or unreadable discover spec is skipped.
func prescanDiscoveredPluginManifests(data []byte, baseDir string, allData *[]byte) {
	var doc struct {
		Discover spec.DiscoverConfig `yaml:"discover"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return
	}
	for _, disc := range doc.Discover {
		if disc.Path == "" {
			continue
		}
		manifest := disc.Manifest
		if manifest == "" {
			manifest = spec.UnifiedFileName
		}
		root := disc.Path
		if !filepath.IsAbs(root) {
			root = filepath.Join(baseDir, root)
		}
		dirs, err := loader.FindEntityDirs(root, manifest, disc.Recursive)
		if err != nil {
			continue
		}
		for _, dir := range dirs {
			b, err := os.ReadFile(filepath.Join(dir, manifest))
			if err != nil {
				continue
			}
			prescanPluginManifestData(b)
			*allData = append(*allData, b...)
		}
	}
}

// prescanImportedProjectEntries walks one manifest's `import:` entries. The entries resolve to
// one of three shapes, and each is prescanned by the mechanism that shape needs:
//
//   - a LOCAL PROJECT DIRECTORY (the umbrella's `- strata-cli: ./plugin-strata`, `- arch:
//     ./charly`): a plugin repo's root manifest declares no `plugin:` block at all — it declares
//     `discover:`, and its providers live in `candy/<name>/charly.yml`. Only prescanProjectDir
//     reaches them, exactly like the root file's own tree.
//   - a FLAT local sibling FILE (the per-kind split, `- vm.yml`): read directly, so its own
//     plugin refs and primaries reach the parse like the root file's.
//   - a `@github` ref: resolved to the checkout/cache path the parse itself reads (local
//     box/<ns> checkout first), then walked as the project it is.
//
// Best-effort per entry: an unresolvable ref or an unreadable file prescans nothing.
func prescanImportedProjectEntries(data []byte, baseDir string, allData *[]byte, visited map[string]bool) {
	// Import MUST use the canonical mixed-shape decoder (spec.ImportList): `import:` is a list
	// whose items are EITHER a bare string (a flat import — the per-kind sibling-file split,
	// e.g. `- vm.yml`) OR a single-key `alias: ref` map. Decoding it as []map[string]string
	// made a bare-string entry fail the unmarshal, skipping the local discover walk AND the
	// import leg: a project with a flat import plus any plugin-provided kind (e.g. `pipeline:`)
	// then failed to parse EVERY document with "no kind discriminator", because the plugin's
	// kind word was never prescanned. spec.ImportList is the ONE decoder (R3).
	var doc struct {
		Import spec.ImportList `yaml:"import"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return
	}
	for _, imp := range doc.Import {
		ref := strings.TrimSpace(imp.Ref)
		if ref == "" {
			continue
		}
		if strings.HasPrefix(ref, "@") {
			if imp.Namespace == "" {
				continue
			}
			dir, err := resolveImportedProject(imp.Namespace, strings.TrimPrefix(ref, "@"), baseDir)
			if err != nil {
				continue
			}
			prescanProjectDir(dir, allData, visited)
			continue
		}
		p := ref
		if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			prescanProjectDir(p, allData, visited)
			continue
		}
		prescanAndCollect(p, allData)
	}
}

// prescanProjectDir walks ONE imported project from its own root: its manifest (whose `plugin:`
// declarations register), its `discover:` tree (where a plugin repo's candy manifests — and so its
// command/kind/deploy words — live), and, recursively, its OWN `import:` entries, which is how the
// composed namespace graph is assembled (the charly repo's own `arch`/`cachyos`/… imports, and
// theirs in turn). visited holds the already-walked project directories, so a diamond re-import, a
// self-import, or a cycle (the loader's main↔cachyos precedent) walks each directory ONCE and
// terminates. Best-effort: an unreadable manifest walks nothing.
func prescanProjectDir(dir string, allData *[]byte, visited map[string]bool) {
	if dir == "" {
		return
	}
	abs := absPrescanDir(dir)
	if visited[abs] {
		return
	}
	visited[abs] = true
	manifest := filepath.Join(dir, spec.UnifiedFileName)
	data, err := os.ReadFile(manifest)
	if err != nil {
		return
	}
	prescanPluginManifestData(data)
	*allData = append(*allData, data...)
	prescanDeclaredReleases(data, dir)
	prescanDiscoveredPluginManifests(data, dir, allData)
	prescanImportedProjectEntries(data, dir, allData, visited)
}

// absPrescanDir normalizes a project directory to the key the import walk dedups on, so a relative
// and an absolute spelling of the same directory are one visit.
func absPrescanDir(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

// prescanAndCollect registers the external words a FLAT-imported local file declares AND appends
// its bytes to allData for the remote ref leg, in one read. Best-effort: a missing/unreadable file
// registers nothing and appends nothing, exactly like the byte-gated per-manifest prescan it
// wraps.
func prescanAndCollect(path string, allData *[]byte) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	prescanPluginManifestData(b)
	prescanDeclaredReleases(b, filepath.Dir(path))
	*allData = append(*allData, b...)
}

// resolveImportedProject resolves one `import:` ref to the directory holding its manifest —
// the local submodule checkout when the ref maps to one, else the fetched cache path. Var, not
// func, so a test can substitute a local directory (mirroring resolveRemotePluginRepo).
var resolveImportedProject = func(name, ref, baseDir string) (string, error) {
	// LOCAL FIRST, because the parse reads local first. An import whose repo is checked out as
	// this project's box/<namespace> submodule is parsed FROM THAT CHECKOUT (the error path a
	// failing box names is box/<name>/charly.yml, not a cache dir). Prescanning the pinned
	// cache instead would read a DIFFERENT tree than the one being parsed — the pin and the
	// submodule drift routinely — and register primaries that do not match the manifest whose
	// steps are about to be desugared.
	if local := filepath.Join(baseDir, "box", name); local != "" {
		if _, err := os.Stat(filepath.Join(local, spec.UnifiedFileName)); err == nil {
			return local, nil
		}
	}
	// Otherwise the pinned ref, WITH its version: stripping the pin would prescan the import's
	// default branch instead of the commit the project actually composes.
	_, cachePath, err := requireProjectLoader().CanonicalRef(hostInProcCtx(), "@"+ref, baseDir)
	return cachePath, err
}

// remotePrescanRefRe matches the @github.com/opencharly/... plugin candy refs a project's
// require:/candy: lists carry (the candy de-submodule cutover's standalone pins). The capture
// is the FULL ref path (repo[/subpath]): a config candy ref is the bare repo
// (github.com/opencharly/layer-<name>), a plugin candy ref carries the /candy/<name> subpath
// (github.com/opencharly/plugin-<name>/candy/plugin-<name>) because the plugin manifest lives
// at candy/<name>/charly.yml inside the repo, not the repo root.
var remotePrescanRefRe = regexp.MustCompile(`@github\.com/opencharly/([a-zA-Z0-9._/-]+):(v[0-9]+\.[0-9]+\.[0-9]+)`)

// prescanRemotePluginManifests is the REMOTE-REF-AWARE leg of the parse-time prescan (the
// candy de-submodule cutover, Phase 4): after the in-repo candy/ dirs are deleted, the plugin
// manifests that declare external deploy/kind/command words live in the STANDALONE repos. The
// project's root charly.yml require:/candy: lists pin them via @github.com/opencharly/... refs,
// so this leg fetches each pinned repo (the same standalone fetch the runtime scan uses —
// requireProjectLoader().EnsureRepoDownloaded) and prescans the fetched candy/<name>/charly.yml
// manifests, registering their declared words at parse time — restoring the pre-cutover
// parse-time recognition that the in-repo discover walk provided. Best-effort: an unfetchable
// ref or a non-plugin manifest is skipped, never fatal.

// builtinOnlyInvocation reports whether the current invocation is a builtin command
// that cannot need an external command/deploy word (version, help, settings, ssh).
// The prescan's remote fetch (fetching every pinned plugin repo to register its words
// in the Kong grammar) is skipped for these — the 13s `charly version` hang (issue
// #423) was the prescan fetching 30+ repos for a command that never needs them.
func builtinOnlyInvocation() bool {
	args := os.Args
	if len(args) < 2 {
		return true // bare `charly` → help
	}
	switch args[1] {
	case "version", "help", "--help", "-h", "settings", "ssh":
		return true
	}
	return false
}

// resolveRemotePluginRepo resolves a pinned plugin repo to its on-disk path, fetching it
// through the same clone-and-cache machinery the runtime scan uses (CanonicalRef).
//
// A package var, not a direct call, so the prescan's ROUTING is testable without a
// network fetch: the decision under test is "does the remote leg run at all", and that is
// exactly what regressed when the leg sat behind the discover: early return. A test
// substitutes a local directory here and asserts the declared words get registered.
var resolveRemotePluginRepo = func(repoPath, baseDir string) (string, error) {
	_, cachePath, err := requireProjectLoader().CanonicalRef(hostInProcCtx(), "@"+repoPath, baseDir)
	return cachePath, err
}

func prescanRemotePluginManifests(rootData []byte, baseDir string) {
	if !bytes.Contains(rootData, []byte("@github.com/opencharly/")) {
		return
	}
	// LAZY: the remote fetch exists only to register EXTERNAL command/deploy words in
	// the Kong grammar before parse. A builtin command (version, help, settings, ssh)
	// never needs an external word, so fetching 30+ pinned repos for it is pure
	// overhead — the 13s `charly version` hang (issue #423). Skip the fetch for
	// builtin-only invocations.
	if builtinOnlyInvocation() {
		return
	}
	seen := map[string]bool{}
	for _, m := range remotePrescanRefRe.FindAllStringSubmatch(string(rootData), -1) {
		// The regex captures everything after the literal @github.com/opencharly/ prefix, so
		// m[1] is repo[/subpath] (e.g. plugin-example-structkind/candy/plugin-example-
		// structkind for a plugin candy, or layer-ripgrep for a config candy). The repo is
		// the FIRST segment; any remaining segments (e.g. candy/plugin-<name>) are the
		// manifest dir relative to the fetched repo root — mirroring the runtime scan's
		// bare-ref split (loaderkit.ScanRemoteCandy).
		refPath := m[1]
		segs := strings.Split(refPath, "/")
		if len(segs) < 1 || segs[0] == "" {
			continue
		}
		subPath := strings.Join(segs[1:], "/")
		// ONLY plugin candies can declare external words: a plugin manifest lives at
		// candy/plugin-<name>/charly.yml inside its repo (the subpath starts with
		// candy/plugin-). Config candies (layer-/pod-<name>, bare repo refs) never carry a
		// `plugin:` block, so fetching them here is pure overhead — the Phase-4 prescan
		// cost RCA (46 refs fetched, only 13 plugin). Skip every non-plugin ref.
		if !strings.HasPrefix(subPath, "candy/plugin-") {
			continue
		}
		repoPath := "github.com/opencharly/" + segs[0]
		if seen[repoPath] {
			continue
		}
		seen[repoPath] = true
		cachePath, err := resolveRemotePluginRepo(repoPath+":"+m[2], baseDir)
		if err != nil {
			continue
		}
		manifest := filepath.Join(cachePath, subPath, spec.UnifiedFileName)
		prescanPluginManifest(manifest)
	}
}

// prescanPluginManifest reads one manifest from disk and prescans its declarations — the
// path-taking form the remote leg uses (it resolves a repo to a manifest path it then reads).
func prescanPluginManifest(path string) {
	if data, err := os.ReadFile(path); err == nil {
		prescanPluginManifestData(data)
	}
}

// prescanPluginManifestData reads ONE manifest's `plugin: providers:` declarations (and its
// `plugin: primary:` scalar-sugar map) FROM BYTES the caller already holds, and registers each
// external DEPLOY substrate word (the PARSE-time loader recognition that lets a root-charly.yml bed
// using an external deploy substrate as its entity discriminator LOAD before the provider
// connects) AND each external COMMAND word (the CLI-grammar recognition that lets `charly <word>`
// parse before the provider connects — consumed EARLY by prescanProjectCommandWords in main, ahead
// of kong.Parse) AND each external KIND word (the parse-time `kind: <plugin-word>` recognition).
// External VERB words are NOT registered here: they are needed only at Validate
// (opActsInBuildDeploy), and a @github-composed plugin candy is fetched only DURING the scan (after
// this parse-time prescan), so verbs register post-scan from the candy map
// (registerExternalVerbsFromCandies). The byte-gate skips every non-plugin manifest before paying
// for a YAML parse. Best-effort.
func prescanPluginManifestData(data []byte) {
	if !bytes.Contains(data, []byte("plugin:")) {
		return
	}
	var root any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return
	}
	var providers []string
	collectPluginProviders(root, &providers)
	collectPluginPrimaries(root)
	for _, p := range providers {
		class, word, parent, ok := splitCapability(p)
		if !ok {
			continue
		}
		switch class {
		case ClassDeployTarget:
			registerDeclaredDeploySubstrate(word)
		case ClassCommand:
			registerDeclaredExternalCommand(word, parent)
		case ClassKind:
			registerDeclaredKind(word)
		}
	}
}

// collectPluginPrimaries recursively registers every `plugin: { primary: {word:
// field} }` scalar-sugar declaration in a decoded manifest — the byte-gated
// prescan twin of the served ProvidedCapability.Primary, needed BEFORE the
// out-of-process provider connects (the parse-time desugar runs pre-connect).
func collectPluginPrimaries(v any) {
	switch t := v.(type) {
	case map[string]any:
		if pv, ok := t["plugin"].(map[string]any); ok {
			if prim, ok := pv["primary"].(map[string]any); ok {
				for word, field := range prim {
					if f, ok := field.(string); ok && f != "" {
						// best-effort: a collision registers nothing (the provider
						// registration gate reports it loudly later)
						_ = registerPluginPrimary(word, f)
					}
				}
			}
		}
		for _, cv := range t {
			collectPluginPrimaries(cv)
		}
	case []any:
		for _, cv := range t {
			collectPluginPrimaries(cv)
		}
	}
}

// collectPluginProviders recursively gathers every `plugin: { providers: [...] }`
// capability string in a decoded node-form manifest (the plugin block sits on a
// `<name>-decl:` CHILD node, so a generic descent finds it regardless of nesting).
func collectPluginProviders(v any, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		if pv, ok := t["plugin"].(map[string]any); ok {
			if provs, ok := pv["providers"].([]any); ok {
				for _, p := range provs {
					if s, ok := p.(string); ok {
						*out = append(*out, s)
					}
				}
			}
		}
		for _, child := range t {
			collectPluginProviders(child, out)
		}
	case []any:
		for _, e := range t {
			collectPluginProviders(e, out)
		}
	}
}
