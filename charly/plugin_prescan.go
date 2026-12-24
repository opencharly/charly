package main

// plugin_prescan.go — the words that plugins declare, by class, known without starting a plugin.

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
	// declaredKind holds the kind words that plugins declare. declaredDeployMu guards it.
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

// recognizedStructuralKind reports whether a registered provider serves word as a kind with members.
func recognizedStructuralKind(word string) bool {
	prov, ok := providerRegistry.ResolveKind(word)
	if !ok {
		return false
	}
	sc, ok := prov.(spec.StructuralKindCarrier)
	return ok && sc.IsStructuralKind()
}

// isDeclaredExternalKind reports whether a plugin declares the kind word.
func isDeclaredExternalKind(word string) bool {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredKind[word]
}

// externalKindMayNestMembers reports whether a node of the kind word may have members: a structural kind may,
// and so may a declared kind whose provider is not registered.
func externalKindMayNestMembers(word string) bool {
	if recognizedStructuralKind(word) {
		return true
	}
	return isDeclaredExternalKind(word)
}

// registerDeclaredKind records one kind word that a plugin declares.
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

// finalizeDeclaredKindConnections clears the kept error of each word that is registered now, and of no other.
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

// recognizedDeploySubstrate reports whether a deployment kind of this name is registered or declared.
func recognizedDeploySubstrate(word string) bool {
	if _, ok := providerRegistry.ResolveDeploy(word); ok {
		return true
	}
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	return declaredDeploySubstrate[word]
}

// isExternalDeploySubstrate reports whether a plugin outside this binary serves the deployment kind.
func isExternalDeploySubstrate(target string) bool {
	if target == "" {
		return false
	}
	if spec.ResourceKindSet()[target] {
		return externalizedDeploySubstrates[target] && recognizedDeploySubstrate(target)
	}
	return recognizedDeploySubstrate(target)
}

// isDeclaredExternalVerb reports whether a plugin declares the verb word.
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

// resolveImportedProject returns the directory that holds the manifest of an `import:` ref. A test replaces it.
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
