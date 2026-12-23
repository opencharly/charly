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
	"fmt"
	"os"
	"path/filepath"

	"sync"

	"github.com/opencharly/spec/spec"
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
	// shared post-scan declared-word state. Shares declaredDeployMu (the one lock).
	declaredExternalVerb = map[string]bool{}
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
// STRUCTURAL entity (F5) — a plugin kind whose opLoad reply is a spec.Deploy member tree the host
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

// declaredKindConnectErr retains the actual host build/connect failure for a
// declared external kind. The normalizer still permits read-only discovery of
// unrelated nodes, but its mandatory warning must carry the actionable cause.
var declaredKindConnectErr = map[string]error{}

func declaredKindConnectError(word string) error {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredKindConnectErr[word]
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
	_, cachePath, err := coreCanonicalRef("@"+ref, baseDir)
	return cachePath, err
}

// prescanRemotePluginManifests is the REMOTE-REF-AWARE leg of the parse-time prescan (the
// candy de-submodule cutover, Phase 4): after the in-repo candy/ dirs are deleted, the plugin
// manifests that declare external deploy/kind/command words live in the STANDALONE repos. The
// project's root charly.yml require:/candy: lists pin them via @github.com/opencharly/... refs,
// so this leg fetches each pinned repo (the same standalone fetch the runtime scan uses —
// coreEnsureRepoDownloaded) and prescans the fetched candy/<name>/charly.yml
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
