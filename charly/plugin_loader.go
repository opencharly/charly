package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/opencharly/spec/spec"

	"cuelang.org/go/cue"

	"github.com/opencharly/spec/schemacompose"
)

// compileBasePlusServed unifies a COMPOSED unit onto charly's BASE-and-units value — the
// value a plugin's authored plugin_input validates against.
//
// Each element is already a CUE MODULE INSTANCE (schemacompose.ServedText, built in this
// package's cueSchemaCtx), never source text. The unit boundary is what makes a plugin
// able to IMPORT `github.com/opencharly/spec/schema` at all: a served unit may now carry
// an import clause (opencharly/spec#294 made spec a CUE package in a module; sdk#490
// made every compile site module-aware), and N units joined into ONE compilation unit
// put N import clauses in one file — which is not CUE ("expected label or ':', found
// 'STRING'"), so the joined-text shape fails before resolution is even attempted.
// Composing each unit on its own and unifying the VALUES keeps the unit boundary where
// CUE's own package boundary is: one package per plugin.
// It unifies ONE unit at a time onto the RUNNING value, never the whole set from scratch:
// a registration that re-unified N units onto the base made loading quadratic in the number
// of plugins (measured: 63 builtin units took 26 s against 1.4 s before), while one unify per
// registration is linear and lands at the same value.
func compileBasePlusServed(prev cue.Value, unit cue.Value) (cue.Value, error) {
	v := prev.Unify(unit)
	return v, v.Err()
}

// pluginSchemaSet is the process-wide compiled plugin schema: the base schema &
// Σ(every loaded unit's COMPOSED schema, one module instance per unit). Each plugin
// (builtin at process start, external at connect) adds its served schema through
// registerPluginUnitSchema, which grows the unified value by one unify per registration.
// validateAuthoredPluginInput reads from it.
//
// defOwners + srcSeen are the DECLARATION-IDENTITY index the collision gate consults.
// CUE UNIFIES same-name definitions across sources in one package, so the splice
// accepts a def-name collision without a word; nothing in the merged value can say
// "this def was declared twice", and a value comparison CANNOT decide it either
// (MEASURED: unifying plugin-matching's `(#MatchingMatcher | [...#MatchingMatcher])`
// with ITSELF already yields a value that is not Equals to the original and is
// strictly LOOSER — `_`/disjunction normalization is not idempotent). The gate is
// therefore keyed on declaration IDENTITY, which is sound by construction:
// defOwners is def name → the ONE unit that declared it (its registry identity — the
// unit's declared capability words — plus its display name for the error message),
// and srcSeen is the set of exact source strings already spliced.
type pluginSchemaSet struct {
	mu        sync.Mutex
	units     []cue.Value            // each unit's composed schema, in registration order
	unified   cue.Value              // base & Σ(units), grown one unify per registration
	defOwners map[string]defDeclarer // top-level def name → the declaring unit
	srcSeen   map[string]bool        // exact served-schema source strings already spliced
	inputDefs map[string]string      // provKey → def
	// defSources is a definition's name with the CUE source that declares it.
	defSources map[string]string
}

// defDeclarer is the unit that declared a top-level def: identity is the unit's
// registry identity (see unitSchemaIdentity) — two units sharing it are the SAME
// plugin re-registering its schema, which CUE must be free to merge; name is the
// display name the collision error reports.
type defDeclarer struct {
	identity string
	name     string
}

// unitSchemaIdentity is the identity a served schema's defs are owned under. A unit's
// registry identity IS its declared capability words, so two registrations that declare
// the same capabilities are the same plugin (a re-registration — e.g. the builtin gate
// re-run, or the same plugin loaded from a second copy of its source); a registration
// declaring a DIFFERENT capability word is a different plugin, and a def name shared with
// it is the collision this gate exists for. A unit declaring no capability (a pure "doc
// schema" unit) is identified by its display name.
func unitSchemaIdentity(name string, s PluginSchema) string {
	if len(s.InputDefs) == 0 {
		return name
	}
	keys := make([]string, 0, len(s.InputDefs))
	for k := range s.InputDefs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

var pluginSchemas = &pluginSchemaSet{
	defSources: map[string]string{},
	inputDefs:  map[string]string{},
	defOwners:  map[string]defDeclarer{},
	srcSeen:    map[string]bool{},
}

// registerPluginUnitSchema is THE plugin schema load gate — byte-identical for a
// builtin (in-proc) and an external (out-of-proc) unit (the zero-distinction
// requirement). It rejects an empty schema, a schema that will not splice onto the
// base (base & plugin), and a declared input def the schema does not define. On
// success it commits the unit's schema into the process-wide set and recompiles
// base & Σ. (directive: a proper schema is evaluated every time a plugin loads.)
func registerPluginUnitSchema(name string, s PluginSchema) error {
	if strings.TrimSpace(s.CueSource) == "" {
		// NO SCHEMA-LESS PLUGINS. Every
		// plugin MUST serve a non-empty, self-contained CUE schema — its single
		// source for typed params, charly.yml/env configuration, runtime validation,
		// and Go code generation. There is no input-less exemption: a plugin whose
		// capability declares no structured input (a pass-through command, a
		// substrate kind, a deploy target) still ships its schema — the "doc schema"
		// — so EVERY plugin presents the same CUE-validated, code-generated surface
		// with no exceptions. The sdk enforces the same rule on the serving side
		// (BuildCapabilitiesWithRequires), so a plugin cannot reach the wire without
		// one; this gate is the host's byte-identical enforcement of it.
		return fmt.Errorf("plugin %q served an EMPTY CUE schema: every plugin MUST serve a non-empty schema (there is no schema-less plugin)", name)
	}
	pluginSchemas.mu.Lock()
	defer pluginSchemas.mu.Unlock()
	// PER-UNIT COMPOSE is a precondition of the collision gate below, and the contract in its
	// own right: the gate reads a unit's declared def names PER SOURCE, so a unit must compose
	// as a unit — on its own, before it is unified onto the base. It is composed EXACTLY as the
	// serve side composes it (schemacompose.ServedText: one CUE module instance, with the plugin's own
	// module declaration when it ships one and the derived one otherwise), so the host and the
	// serve side judge the same schema with the same code. A unit that references a def nobody
	// declares does not compose, and that is a hard error here, never a silent skip.
	unit, err := schemacompose.ServedText(cueSchemaCtx(), s.CueSource)
	if err != nil {
		return fmt.Errorf("plugin %q: served schema does not compose on its own (a plugin schema is ONE CUE module package; it must compose alone AND unify onto the base): %w", name, err)
	}
	newDefs, err := topLevelDefNames(unit)
	if err != nil {
		return fmt.Errorf("plugin %q: served schema defs: %w", name, err)
	}
	replay := pluginSchemas.srcSeen[s.CueSource]
	// THE DEF-NAME COLLISION GATE (charly#770) — DECLARATION IDENTITY, never a value
	// comparison. It runs BEFORE this unit's schema is committed and names BOTH plugins and
	// the def. A replay (the exact same source string spliced before — the builtin gate
	// re-run from a cleared state, or the embedded-defaults path re-registering a unit) is
	// not a new declaration and is idempotent. A plugin re-declaring a def the BASE already
	// declares is deliberately NOT gated here: the plugin's served schema composes ALONE (as
	// its own offline module instance) and unifies onto the base, and a schema that needs a
	// base-owned shape IMPORTS it from the contract module (`github.com/opencharly/spec/schema`
	// — plugin-tunnel does exactly that for #TunnelConfig / #TunnelPort). A value-based "is
	// the merge a no-op?" allowance would be UNSOUND there — MEASURED:
	// unifying plugin-matching's own disjunctive defs with themselves is already not
	// Equals-equal and yields a strictly LOOSER value.
	if !replay {
		newIdentity := unitSchemaIdentity(name, s)
		for _, d := range newDefs {
			if prev, ok := pluginSchemas.defOwners[d]; ok && prev.identity != newIdentity {
				return fmt.Errorf("plugin %q: its served schema re-declares %s, already declared by plugin %q — CUE UNIFIES same-name definitions across sources, so the splice silently merges the two shapes into one and EVERY plugin sharing %s then rejects its own authored input (a def-name collision is never resolvable by unification). Give the def a plugin-scoped name (the documented per-plugin convention is `#<Word>Input`) or delete the duplicate declaration",
					name, d, prev.name, d)
			}
		}
	}
	// The gate table is filled only AFTER the def-name collision gate has PASSED: a unit that
	// fails that gate returns above, so it can never leave a def -> source mapping behind for
	// kindGates() to serve as a kind's schema source.
	for _, d := range newDefs {
		pluginSchemas.defSources[d] = s.CueSource
	}
	merged := pluginSchemas.units
	v := pluginSchemas.unified
	if !replay {
		merged = append(append([]cue.Value(nil), pluginSchemas.units...), unit)
		if len(pluginSchemas.units) == 0 {
			// The base is composed LAZILY (cue_schema.go): a command that never loads a plugin
			// must not pay for it, so the first unit is what materializes it.
			v = sharedCueSchema()
		}
		v, err = compileBasePlusServed(v, unit)
		if err != nil {
			return fmt.Errorf("plugin %q: schema does not splice onto the base (base & plugin): %w", name, err)
		}
	}
	for key, def := range s.InputDefs {
		d := v.LookupPath(cue.ParsePath(def))
		if d.Err() != nil {
			return fmt.Errorf("plugin %q: provides %s but its schema defines no %s: %w", name, key, def, d.Err())
		}
	}
	pluginSchemas.units = merged
	pluginSchemas.srcSeen[s.CueSource] = true
	identity := unitSchemaIdentity(name, s)
	for _, d := range newDefs {
		if _, taken := pluginSchemas.defOwners[d]; !taken {
			pluginSchemas.defOwners[d] = defDeclarer{identity: identity, name: name}
		}
	}
	for key, def := range s.InputDefs {
		pluginSchemas.inputDefs[key] = def
	}
	pluginSchemas.unified = v
	return nil
}

// topLevelDefNames returns the top-level CUE DEFINITION names (`#Name`) a compiled schema
// value declares, sorted. The collision gate's per-source collect: it is the ONLY way to see
// a collision, because the merged compile cannot distinguish "declared twice" from
// "declared once" — the merge already succeeded.
func topLevelDefNames(v cue.Value) ([]string, error) {
	it, err := v.Fields(cue.Definitions(true))
	if err != nil {
		return nil, err
	}
	var out []string
	for it.Next() {
		s := it.Selector()
		// `#Name` is a definition; `_name` (a hidden field, also IsDefinition per CUE) is
		// package-private and cannot collide across sources, so it is not indexed.
		if !s.IsDefinition() || !strings.HasPrefix(s.String(), "#") {
			continue
		}
		out = append(out, s.String())
	}
	sort.Strings(out)
	return out, nil
}

// kindGates snapshots each recognized kind word's DECLARED gate — the def name the served
// schema declares for that word plus the source carrying it — as spec.Threaded.KindGates DATA.
// The sdk's ApplyCueDefaults resolves a kind's def through the gate FIRST (a body that moved
// into a plugin is reachable only that way); a word with no matching served def has no gate and
// keeps the base-schema resolution. The def convention is `#` + the word (case-insensitive:
// `#Vm` for `vm`), which is what the served plugin schemas use.
func (s *pluginSchemaSet) kindGates(words map[string]bool) map[string]spec.KindGate {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]spec.KindGate, len(words))
	for w := range words {
		for d, src := range s.defSources {
			if strings.EqualFold(strings.TrimPrefix(d, "#"), w) {
				g := spec.KindGate{Def: d, Source: src}
				// The WIRE twin, when the unit declares one: `#<Word>Value` is the def the
				// plugin's WIRE value takes where it differs from the authored body (vm is the
				// live instance — #Vm authored, #VmValue wire).
				wire := "#" + strings.ToUpper(w[:1]) + w[1:] + "Value"
				if _, ok := s.defSources[wire]; ok {
					g.WireDef = wire
				}
				out[w] = g
				break
			}
		}
	}
	return out
}

// validateAuthoredPluginInput validates the plugin_input of a verb. It is THE only plugin_input validator — schema-source
// agnostic (the def comes from the process-wide set the load gate fills, so a
// builtin and an external are validated identically). A missing def, an
// uncompilable input, or a failed constraint (e.g. the externalprobe marker's
// `& !=""`) is a hard error, never a silent runtime surprise.
func validateAuthoredPluginInput(word string, inputJSON []byte) error {
	pluginSchemas.mu.Lock()
	def, ok := pluginSchemas.inputDefs[provKey(ClassVerb, word)]
	unified := pluginSchemas.unified
	pluginSchemas.mu.Unlock()
	if !ok {
		return fmt.Errorf("plugin verb:%s: no input def registered (schema not loaded)", word)
	}
	d := unified.LookupPath(cue.ParsePath(def))
	if d.Err() != nil {
		return fmt.Errorf("plugin verb:%s: schema missing %s: %w", word, def, d.Err())
	}
	in := cueSchemaCtx().CompileBytes(inputJSON)
	if in.Err() != nil {
		return fmt.Errorf("plugin verb:%s: input: %w", word, in.Err())
	}
	if err := d.Unify(in).Validate(cue.Concrete(true)); err != nil {
		return fmt.Errorf("plugin verb:%s: plugin_input fails %s: %w", word, def, err)
	}
	return nil
}

// safePluginBinName flattens a candy key (which may be an @github ref with
// slashes/colons) to a single filesystem-safe filename for the built binary.
//
// It stays HERE regardless of where the plugin BUILD lives, because it is not a build concern: it
// is the core-local naming rule for a BAKED binary's filename (bakedPluginFileName), and it must
// agree with whatever the bake side uses (buildcache.SafePluginBinName performs the same
// flattening) or a baked binary would not be found under the name the bake wrote.
func safePluginBinName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		default:
			return '_'
		}
	}, name)
}

// bakedPluginDir is where the charly package installs plugins. CHARLY_PLUGIN_DIR names a directory that is
// searched before it, and CHARLY_PLUGIN_ONLY=1 leaves this one out.
const bakedPluginDir = "/usr/lib/charly/plugins"

// bakedPluginFileName is the name of a plugin's program in a plugin directory: the last part of the plugin's
// path.
func bakedPluginFileName(name string) string {
	return safePluginBinName(filepath.Base(name))
}

// packagedInstallExe is the executable path `packagedInstall` inspects. A var (not a direct
// os.Executable call) so tests can simulate a packaged vs dev/worktree install without
// relocating the test binary.
var packagedInstallExe = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}()

// packagedInstallDirs are the FHS bin dirs that own bakedPluginDir. The packaged install (the
// charly candy's distro package) places the binary at /usr/bin/charly and bakes plugins to
// /usr/lib/charly/plugins; a binary anywhere else is a dev/worktree build, and the FHS plugin
// dir belongs to a DIFFERENT charly install whose plugins were built against a different API
// version (issue #328).
var packagedInstallDirs = []string{"/usr/bin", "/usr/local/bin"}

// packagedInstall reports whether the running charly binary is itself installed in the FHS
// location that owns bakedPluginDir. Only a packaged install (or a deployed container, where
// the charly candy installs the binary to /usr/bin/charly) may load the FHS plugin dir; a
// dev/worktree binary must not silently reach into the installed package's plugins.
func packagedInstall() bool {
	dir := filepath.Dir(packagedInstallExe)
	for _, d := range packagedInstallDirs {
		if dir == d {
			return true
		}
	}
	return false
}

// devPluginDirWarned gates the one-time warning in warnSkippedFHSPlugins so a dev binary does
// not spam the warning on every invocation.
var devPluginDirWarned sync.Once

// warnSkippedFHSPlugins emits a one-time loud warning when the running binary is a dev/worktree
// build (not installed at the FHS location) but the installed package's plugin dir exists with
// baked plugins. The dev binary deliberately does NOT load them — they were built against a
// different charly version (issue #328) — and the warning makes that skip visible instead of
// silent.
func warnSkippedFHSPlugins() {
	devPluginDirWarned.Do(func() {
		entries, err := os.ReadDir(bakedPluginDir)
		if err != nil {
			return // no installed package plugins — nothing to warn about
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".providers") {
				fmt.Fprintf(os.Stderr, "WARNING: charly is a dev/worktree build (not installed at %s); NOT loading the installed package's plugins from %s (they may be built against a different charly version). Set CHARLY_PLUGIN_DIR to load plugins from a custom location.\n", strings.Join(packagedInstallDirs, " or "), bakedPluginDir)
				return
			}
		}
	})
}

// bakedPluginDirs returns the plugin directories to search: $CHARLY_PLUGIN_DIR first, then the package's own.
// $CHARLY_PLUGIN_ONLY=1 leaves the package's out, and so does a charly that is not the installed one, because
// those plugins belong to another build.
func bakedPluginDirs() []string {
	dirs := []string{}
	if d := os.Getenv("CHARLY_PLUGIN_DIR"); d != "" {
		dirs = append(dirs, d)
	}
	if os.Getenv("CHARLY_PLUGIN_ONLY") == "1" {
		return dirs
	}
	if !packagedInstall() {
		warnSkippedFHSPlugins()
		return dirs
	}
	return append(dirs, bakedPluginDir)
}

// bakedPluginBinary returns the program of a plugin in the plugin directories, or "".
func bakedPluginBinary(name string) string {
	for _, d := range bakedPluginDirs() {
		p := filepath.Join(d, bakedPluginFileName(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// bakedPluginBinaries maps a word with its class, such as `command:mcp`, to the program that lies in a plugin
// directory. A word may exist in two classes.
var bakedPluginBinaries = map[string]string{}

// discoverBakedPluginWords reads the `.providers` file beside each program of the plugin directories. It
// registers the command and verb words, and records the program of every word. It starts nothing.
func discoverBakedPluginWords() {
	for _, dir := range bakedPluginDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".providers") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			binPath := filepath.Join(dir, strings.TrimSuffix(e.Name(), ".providers"))
			for _, line := range strings.Split(string(data), "\n") {
				class, word, parent, ok := splitCapability(strings.TrimSpace(line))
				if !ok {
					continue
				}
				// A command needs a grammar entry, and a verb and a kind have to be known by name. The program is
				// recorded for a word of every class.
				switch class {
				case ClassCommand:
					registerDeclaredExternalCommand(word, parent)
				case ClassVerb:
					registerDeclaredExternalVerb(word)
				case ClassKind:
					registerDeclaredKind(word)
				}
				// FIRST dir wins (CHARLY_PLUGIN_DIR ahead of the FHS path) — consistent with
				// bakedPluginBinary's first-hit lookup. Precedence only: a word baked under the
				// FHS path is still discovered when $CHARLY_PLUGIN_DIR lacks it.
				if _, seen := bakedPluginBinaries[providerKey(class, word, parent)]; !seen {
					bakedPluginBinaries[providerKey(class, word, parent)] = binPath
				}
			}
		}
	}
}

// pluginArtifactID renders which program this is: its SHA-256, or its size and time when digest is empty.
func pluginArtifactID(bin, digest string) string {
	st, err := os.Stat(bin)
	if err != nil || st.IsDir() {
		return ""
	}
	if digest != "" {
		return digest
	}
	return fmt.Sprintf("%dB mtime %s", st.Size(), st.ModTime().UTC().Format("2006-01-02T15:04:05Z"))
}

// contentDigestOf returns the store's content address for the bytes at path: "sha256:<hex>", the
// same form storekit hands out. Empty on any read error, so a caller degrades to size + mtime
// rather than failing a run over a provenance line.
func contentDigestOf(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pluginServedLine renders where a plugin's program came from: an override tree, a plugin directory, or a
// build from source.
func pluginServedLine(ref, srcDir, bin, overrideRoot string, baked bool) string {
	id := pluginArtifactID(bin, contentDigestOf(bin))
	if id == "" {
		id = "unknown"
	}
	if overrideRoot != "" {
		return fmt.Sprintf("plugin %s: using LOCAL OVERRIDE %s — serving %s (build %s); source %s", ref, overrideRoot, bin, id, srcDir)
	}
	if baked {
		return fmt.Sprintf("plugin %s: served from baked binary %s (build %s)", ref, bin, id)
	}
	return fmt.Sprintf("plugin %s: served from %s (build %s); source %s", ref, bin, id, srcDir)
}

// reportPluginServed prints pluginServedLine.
func reportPluginServed(ref, srcDir, bin, overrideRoot string) {
	fmt.Fprintln(os.Stderr, pluginServedLine(ref, srcDir, bin, overrideRoot, srcDir == "" || bin == bakedPluginBinary(ref)))
}

// pluginRepoPath returns the repository that a plugin's source names, in the form a CHARLY_REPO_OVERRIDE entry
// is matched in, or "" for a local directory.
func pluginRepoPath(source string) string {
	repoPath := spec.ParseRemoteRef(source).RepoPath
	host, rest, ok := strings.Cut(repoPath, "/")
	if !ok || rest == "" {
		return "" // a bare name / a single path segment names no repo
	}
	if strings.Trim(host, ".") == "" {
		return "" // ".", "..", an absolute or ./-relative path — a local dir, not a repo
	}
	if !strings.Contains(host, ".") {
		// NOT host-qualified — the SHORT form. A DNS host always carries a dot, so the first
		// segment is the OWNER and the repo is the segment after it: the owner/repo HEAD,
		// discarding a candy sub-path exactly as spec.ParseRemoteRef discards it for a
		// host-qualified ref. NormalizeRepoSpec then applies the auto-prefix rule.
		owner, _, _ := strings.Cut(rest, "/")
		if owner == "" {
			return ""
		}
		repoPath, _ = spec.NormalizeRepoSpec(host + "/" + owner)
	}
	return repoPath
}

// collectReferencedPluginWords returns every plugin word that the candies, the boxes and extra name.
func collectReferencedPluginWords(candies map[string]spec.CandyReader, boxes spec.BoxMap, extra []string) map[string]struct{} {
	refs := make(map[string]struct{})
	add := func(w string) {
		if w != "" {
			refs[w] = struct{}{}
		}
	}
	for _, w := range extra {
		add(w)
	}
	// addStep records the one verb of a check step (D-VERB-5).
	addStep := func(st *spec.Step) {
		add(st.Verb)
	}
	for _, candy := range candies {
		if candy == nil {
			continue
		}
		add(candy.GetExternalBuilder())
		steps := candy.Steps()
		for i := range steps {
			addStep(&steps[i])
		}
	}
	for _, raw := range boxes {
		box, ok := spec.DecodeBox(raw)
		if !ok {
			continue
		}
		for i := range box.Step {
			addStep(&box.Step[i])
		}
	}
	return refs
}

// pluginProvidesReferencedWord reports whether ANY of a plugin candy's declared
// providers' words is in the referenced set — the perf-scoping predicate. Class is
// IGNORED (a word match in any class loads the unit): collection is the complete,
// over-load-safe side, so matching on the word alone can never UNDER-load on a class
// mismatch. A malformed capability string is skipped (validate flags it elsewhere).
func pluginProvidesReferencedWord(providers []string, refs map[string]struct{}) bool {
	for _, capability := range providers {
		if _, word, _, ok := splitCapability(capability); ok {
			if _, hit := refs[word]; hit {
				return true
			}
		}
	}
	return false
}

// templateCandyRefs returns the `candy:` refs of a chain of local templates, following `from:`. A `from:` that
// names no local template yields nothing.
func templateCandyRefs(cfg *spec.Config, from string) []string {
	if cfg == nil || from == "" {
		return nil
	}
	var out []string
	seen := map[string]struct{}{}
	for from != "" {
		if _, dup := seen[from]; dup {
			return out
		}
		seen[from] = struct{}{}
		raw, ok := cfg.Local[from]
		if !ok {
			return out
		}
		var tpl struct {
			Candy []string `json:"candy"`
			From  string   `json:"from"`
		}
		if err := json.Unmarshal(raw, &tpl); err != nil {
			return out
		}
		out = append(out, tpl.Candy...)
		from = tpl.From
	}
	return out
}

// resolveDeployNodeByPath finds the deployment of a dotted name, after a leading `vm:` is taken off. It returns
// false when a part of the name does not exist.
func resolveDeployNodeByPath(tree map[string]spec.DeployNode, name string) (*spec.DeployNode, bool) {
	name, _ = spec.SplitVmAddress(name)
	// EXACT full-key match FIRST: a NAMESPACE-QUALIFIED deploy (`<namespace>.<deploy>`)
	// contains dots that are namespace separators, not member-path separators, so the dotted
	// split below would look up a root named `charly` and miss the real entry — the deploy's
	// substrate/verb plugin words would then never load and its provider never connected
	// ("known substrate but its deploy provider is not connected"). A member path
	// (`openclaw-stack.web.db`) only applies when the full key is absent. Mirrors
	// spec.ResolveNodePath's exact-key-first contract (spec#164) — the SAME rule, one per
	// layer (spec for the plugin-side walk, core for the pre-connect plugin-word collection).
	if node, ok := tree[name]; ok {
		return &node, true
	}
	parts := strings.Split(name, ".")
	root, ok := tree[parts[0]]
	if !ok {
		return nil, false
	}
	cur := &root
	for _, seg := range parts[1:] {
		m := cur.MemberByName(seg)
		if m == nil || m.Node == nil {
			return nil, false
		}
		cur = m.Node
	}
	return cur, true
}

// deployConnectRefs is the COMPLETE reference set a deploy's connect is scoped on: the words the
// deploy's PLAN references, plus the provider words of the plugin candies the deploy DECLARES
// (addDeclaredDeployPluginWords — the venue-shell case the plan cannot see).
//
// A pure function of its inputs on purpose: the two halves are useless apart, so this is the unit
// a test can assert. A test that only exercised the second half would stay green if the call were
// removed from here, which is exactly the coverage gap this refactor closes.
func deployConnectRefs(cfg *spec.Config, candyMap map[string]spec.CandyReader, refWords []string, declared []spec.ExtraCandyRef) map[string]struct{} {
	refs := collectReferencedPluginWords(candyMap, cfg.Box, refWords)
	addDeclaredDeployPluginWords(candyMap, declared, refs)
	return refs
}

// addDeclaredDeployPluginWords adds the words of every plugin that a deployment declares. A command inside a
// step's shell text may need such a plugin, and no step names it.
func addDeclaredDeployPluginWords(candyMap map[string]spec.CandyReader, declared []spec.ExtraCandyRef, refs map[string]struct{}) {
	for _, ref := range declared {
		if ref.Ref == "" {
			continue
		}
		candy, ok := candyMap[spec.CandyRefEntry{Raw: ref.Ref}.Bare()]
		if !ok || candy == nil || !candy.IsPluginCandy() {
			continue
		}
		if src := candy.GetPluginSource(); src == "" || src == "builtin" {
			continue
		}
		for _, capability := range candy.GetPluginProviders() {
			if _, word, _, ok := splitCapability(capability); ok {
				refs[word] = struct{}{}
			}
		}
	}
}

// pluginAlreadyConnected reports whether a plugin's words are registered already: one word from the same source,
// or all of them built in. A word from another source is an error.
func pluginAlreadyConnected(name string, source string, providers []string) (bool, error) {
	loaded := false            // some word is already registered from THIS source → the source is loaded
	allDeclaredCovered := true // every declared word is served (builtin, or by the loaded source)
	for _, capability := range providers {
		class, word, parent, ok := splitCapability(capability)
		if !ok {
			continue
		}
		origin, found := providerRegistry.registeredOrigin(class, word, parent)
		if !found {
			// Not registered at all → only the out-of-process load can serve this word.
			allDeclaredCovered = false
			continue
		}
		// A word that this binary serves itself needs no other program.
		if origin == originBuiltin {
			continue
		}
		if origin != source {
			return false, fmt.Errorf("plugin %q provider %s collides with one already registered from %q", name, providerKey(class, word, parent), origin)
		}
		// One word from this source proves that the source is loaded.
		loaded = true
	}
	if loaded {
		return true, nil
	}
	return allDeclaredCovered, nil
}

// pluginScopedOut records the plugins that no part of the work names, by class and word, so an error can tell a
// plugin that was left out from one that is broken.
var pluginScopedOut = map[string]string{}

// recordScopedOutPlugin notes every provider word a perf-scoped-out candy would have served.
func recordScopedOutPlugin(candyName string, providers []string) {
	for _, p := range providers {
		class, word, parent, ok := splitCapability(strings.TrimSpace(p))
		if !ok {
			continue
		}
		k := providerKey(class, word, parent)
		if _, seen := pluginScopedOut[k]; !seen {
			pluginScopedOut[k] = candyName
		}
	}
}

// explainUnresolvedPluginWord says why no provider serves a word: the plugin was left out, its program is missing,
// no plugin directory names the word, or there is no directory to search.
func explainUnresolvedPluginWord(class ProviderClass, word, parent string) string {
	key := providerKey(class, word, parent)
	var b strings.Builder
	// Keep the legacy symptom substring (`plugin <class> "<word>"`) callers and beds match on;
	// append the parent only when the word is a nested command, so its full identity is named.
	if parent == "" {
		fmt.Fprintf(&b, "no provider registered for plugin %s %q", class, word)
	} else {
		fmt.Fprintf(&b, "no provider registered for plugin %s %q (identity %s)", class, word, key)
	}

	// 1. A project candy declares it, but nothing referenced it, so it was never loaded.
	// This is the cause the old message hid most completely: the plugin is fine.
	if candy, ok := pluginScopedOut[key]; ok {
		fmt.Fprintf(&b, "\n  cause: the project candy %q declares %s, but it was not loaded —"+
			" nothing in the resolved work referenced that word (perf-scoping)."+
			"\n  fix: reference the word from the plan being run, or add the candy to the"+
			" bed's add_candy: so the check runner passes it as an extra candy ref", candy, key)
		return b.String()
	}

	// 2. Otherwise report the baked search path exactly as bakedPluginDirs() walked it.
	dirs := bakedPluginDirs()
	if len(dirs) == 0 {
		b.WriteString("\n  cause: the baked-plugin search path is EMPTY —" +
			" $CHARLY_PLUGIN_ONLY=1 drops the FHS path and $CHARLY_PLUGIN_DIR is unset")
		return b.String()
	}

	b.WriteString("\n  searched (in order):")
	foundWord := ""
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			fmt.Fprintf(&b, "\n    %s  (unreadable: %v)", d, err)
			continue
		}
		words := []string{}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".providers") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(d, e.Name()))
			if err != nil {
				continue
			}
			bin := filepath.Join(d, strings.TrimSuffix(e.Name(), ".providers"))
			for _, line := range strings.Split(string(data), "\n") {
				c, w, parent, ok := splitCapability(strings.TrimSpace(line))
				if !ok {
					continue
				}
				words = append(words, providerKey(c, w, parent)+" -> "+filepath.Base(bin))
				if providerKey(c, w, parent) == key {
					if _, statErr := os.Stat(bin); statErr != nil {
						foundWord = fmt.Sprintf("declared by %s but its binary %s is missing",
							e.Name(), bin)
					} else {
						foundWord = fmt.Sprintf("declared by %s and %s exists — the connect"+
							" or schema gate failed; see the preceding warning", e.Name(), bin)
					}
				}
			}
		}
		sort.Strings(words)
		if len(words) == 0 {
			fmt.Fprintf(&b, "\n    %s  (no .providers manifests)", d)
			continue
		}
		fmt.Fprintf(&b, "\n    %s  %s", d, strings.Join(words, ", "))
	}

	if foundWord != "" {
		fmt.Fprintf(&b, "\n  cause: %s", foundWord)
		return b.String()
	}
	fmt.Fprintf(&b, "\n  cause: %s is declared by no .providers manifest on that path, and no"+
		" project candy declares it either."+
		"\n  fix: for a host-built verb plugin, set $CHARLY_PLUGIN_DIR to a directory holding"+
		" the provider binary beside a <binary>.providers manifest listing %s", key, key)
	return b.String()
}
