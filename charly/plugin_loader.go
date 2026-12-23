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
	// defSources is def name → the served CUE source that declares it. It exists for the
	// DECLARED GATE (spec.Threaded.KindGates): the loader resolves a kind's def through the gate
	// the SERVING plugin shipped, so the pair (def, source) must survive the splice. defOwners
	// carries def → unit identity; this carries def → source, which no other map holds.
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

// builtinGateOnce + loadBuiltinPluginUnits gate EVERY in-tree builtin plugin unit's
// schema at process start (directive: a schema is evaluated every time a plugin is
// loaded — a builtin is "loaded" at process start). It obtains each unit through
// InProcTransport — the builtin's Describe channel — so the schema reaches the
// SAME gate (registerPluginUnitSchema) an external's does. Builtin PROVIDERS are
// already registered at init() (RegisterBuiltinPluginUnit); this gates only their
// schemas. Idempotent (sync.Once); a broken builtin schema fails loudly here.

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

// The out-of-tree plugin BUILD lives in sdk/buildcache, and this file owns no cache path.
//
// Two rules follow, and both are why the build-and-cache step is delegated. First, the build
// cache is the content-addressed store keyed by D-STORE-4's inputs, so freshness IS the key: no
// content-stamp sidecar and no source-PATH digest is needed to answer "is this binary still
// current", because a path key cannot answer it — the same source builds under a different path
// per worktree. Second, the per-key lock lives in buildcache under the runtime root, never inside
// the cache tree (the homes rule); and a second os.UserCacheDir() root has no place here, since
// such a root ignores CHARLY_CACHE_DIR.
//
// `-buildvcs=false` is unconditional inside buildcache.Build: `-buildvcs=auto`
// walks `git status` on a subdirectory target and fails DETERMINISTICALLY in a linked worktree
// outside the main repo path — a single `go build` reproduces it, so it is a Go worktree bug and
// not a concurrency race. Every plugin build, test AND production, stays `-buildvcs=false`; there
// is no "future consumer" carve-out (zero readers of the VCS stamp were ever found). The build
// environment's `GOWORK=off` — an out-of-process plugin builds STANDALONE in its own module, since
// a repo-root go.work lists only the compiled-in candies and would reject a non-member dir — is
// applied by buildcache for the same reason, and it joins the cache key's platform axis so the key
// and the build cannot disagree about the environment that produced the bytes.
//
// What does NOT move is the PRECEDENCE decision, which stays in this file (resolvePluginBinary):
// LOCAL OVERRIDE > baked binary > host build. Only the build-and-cache step is delegated.

// bakedPluginDir is the FHS system path the DISTRO PACKAGE owns and lays its baked provider
// binaries into, and where a DEPLOYED container's in-container charly (which has neither the
// candy source nor a go toolchain) finds an external plugin it needs at runtime — e.g. the
// charly-mcp service's `charly mcp serve`.
//
// The BUILD-side bake does NOT write here. A build step writing into this package-owned path
// makes the charly install refuse the image ("exists in filesystem", issue #595), so
// `deploykit.EmitBakedPlugins` bakes into `/usr/local/lib/charly/plugins` — the FHS location for
// locally-installed software, which no distro package owns — and registers it through
// `CHARLY_PLUGIN_DIR`. This path is still SEARCHED, so the package's own plugins keep resolving.
//
// `CHARLY_PLUGIN_DIR` PREPENDS a directory ahead of this one (tests, non-FHS layouts, and the
// image bake above) — it does NOT replace it, so setting it alone cannot HIDE a plugin the
// package baked here. `CHARLY_PLUGIN_ONLY=1` is what drops this path from the search; see
// bakedPluginDirs.
const bakedPluginDir = "/usr/lib/charly/plugins"

// bakedPluginFileName is the filename a baked plugin binary takes under bakedPluginDir.
// It keys by the plugin candy's LEAF name (the last path segment) — STABLE across how the
// candy is referenced: bare `plugin-mcp` in a local composition vs the qualified
// `github.com/org/repo/candy/plugin-mcp` scanned-set key under an @github composition. The
// build-side bake and the in-container loader resolve the candy under different keys
// (the build may see the @github ref while the in-container project sees it bare), so they
// agree ONLY on the leaf. Shared by emitBakedPlugins (bake) + bakedPluginBinary (load), R3.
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

// bakedPluginDirs returns the SEARCH PATH baked plugin binaries (+ their .providers word
// manifests) live on: $CHARLY_PLUGIN_DIR first when set, then the FHS bakedPluginDir.
// The env var reorders precedence; it does not remove the FHS path from the search, because a
// deployed image's in-container charly must still find what the package baked there.
//
// $CHARLY_PLUGIN_ONLY=1 DROPS the FHS path, so the search is exactly $CHARLY_PLUGIN_DIR (or
// empty when that is unset). That is the supported way to resolve AS-IF-UNPACKAGED: on a host
// with the charly package installed, a baked word short-circuits the project scan
// (resolveCommandPluginBinary returns on the first baked hit), so a project's own declaration
// of that word is otherwise unreachable and untestable. Without this, the only way to observe
// the project path was to mask /usr/lib/charly/plugins with a mount namespace.
//
// A dev/worktree binary (not installed at the FHS location) ALSO drops the FHS path — with a
// one-time warning when the installed package's plugins exist — so it never silently loads
// plugins built against a different charly version (issue #328).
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

// bakedPluginBinary returns a pre-built provider binary for `name` if one was baked into
// the image (bake_plugin:), else "".
func bakedPluginBinary(name string) string {
	for _, d := range bakedPluginDirs() {
		p := filepath.Join(d, bakedPluginFileName(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// bakedPluginBinaries maps a baked plugin's provider KEY (class:word, e.g. "command:mcp" or
// "verb:credential") → its binary path, populated by discoverBakedPluginWords from the
// `.providers` manifests baked beside each binary. It lets connectBakedPlugin connect a baked
// COMMAND plugin (the charly-mcp service's `charly mcp serve`) OR a baked VERB plugin (the
// credential store's verb:credential, served by candy/plugin-secrets) in a deployed container
// — or on a host where the plugin is installed alongside the charly binary
// (/usr/lib/charly/plugins) — that has NO candy source to scan. Keyed by class:word (not by
// bare word) because a word may exist in two classes; the lazy-connect resolves on (class, word).
var bakedPluginBinaries = map[string]string{}

// discoverBakedPluginWords reads the `.providers` word manifests baked beside each plugin
// binary (bake_plugin:, or a host install into /usr/lib/charly/plugins), registers their declared
// external COMMAND words into the kong grammar (registerDeclaredExternalCommand) and their external
// VERB words (registerDeclaredExternalVerb) — CHEAPLY, WITHOUT connecting any plugin (the connect is
// lazy, on the first dispatch / ResolveVerb miss, via connectBakedPlugin) — and records EVERY
// declared word, of EVERY class, in bakedPluginBinaries so connectPluginByWordRef can answer for it
// (opencharly/charly#831: a `deploy:` word needs no eager registration, but it does need recording).
// It records class:word → baked-binary in bakedPluginBinaries, so a deployed container (or a
// project-less host where the plugin is installed beside charly) recognizes `charly <word>` for
// a baked command AND resolves verb:<word> for a baked verb (the credential store). A NO-OP when
// no plugins are baked (the dev-host / from-source case): the dirs are absent or hold no
// `.providers` files, and every existing charly invocation is byte-for-byte unchanged.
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
				// Register the EAGER surface per class, then record the binary for EVERY class.
				//
				// Only a command needs a kong grammar entry and only a verb needs the lazy verb
				// dispatch hook, because those are the two classes the CLI reaches BY WORD before any
				// dispatch exists. Every other class — a `deploy:` substrate, a `step:`, a
				// `builder:` — is resolved on demand through connectPluginByWordRef, which consults
				// `bakedPluginBinaries` FIRST, before the project scan. That lookup is class-agnostic
				// by construction (the map is keyed `class:word[:parent]`), so the ONLY thing that
				// stopped a baked DEPLOY-class plugin from being reachable was this switch skipping
				// the record below — which made an R10 bed unable to witness a local
				// `plugin-deploy-pod`, while the same baked directory worked for a verb
				// (opencharly/charly#831). Recording is not registering: no class gains a CLI surface
				// it did not have.
				//
				// A KIND word is the exception to "resolved on demand", and it needs the parse-time
				// set for exactly the reason a `deploy:` word needs its prescan: the kind word IS an
				// authored entity's discriminator, so the project's own charly.yml cannot be PARSED
				// without it (loaderkit's classifyDisc reads spec.Threaded.Kinds, which
				// loaderThreaded builds from the registered providers plus `declaredKind`). A baked
				// plugin's kind therefore has to reach `declaredKind`, or `charly box validate` rejects
				// a perfectly valid `pipeline:` entity in every project that does not re-declare the
				// plugin the image already serves — and the connect pre-pass
				// (connectDeclaredKindPlugins) never learns the word it must connect, so the entity
				// would decode via nothing at all (opencharly/charly#1006). Registering it here is
				// what makes a baked kind the peer of a COMPILED-IN one, which reaches the same set
				// through providerRegistry.allProviders().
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

// pluginArtifactID renders the identity of the bytes at bin. The identity is the CONTENT ADDRESS —
// `sha256:<hex>` over the bytes — which is the same string the store addresses a host-built
// payload blob by, so the line names something a reader can look up rather than a file a later
// build may overwrite.
//
// The digest is supplied by the caller (the sole production caller is pluginServedLine, which
// passes contentDigestOf(bin)); an empty digest falls back to size + mtime. NOTE what that means
// for a BAKED binary: it carries no store entry, but its bytes are still hashed, so it is rendered
// with its own content address rather than falling back — the digest identifies the BYTES, not the
// store entry, and TestPluginServedLine_DistinguishesEveryServedArtifact pins that. Empty when bin
// cannot be stat'd.
//
// The content address replaces the old `.stamp` sidecar (plugin_build_stamp.go, deleted with this
// cutover): freshness IS the cache key now, so there is no stamp file to read and nothing to keep
// in step. Deriving the digest in this process — rather than threading buildcache.Result through
// every provenance caller — is deliberate: the digest is a pure function of the bytes, so a
// host-built view and a baked file are identified by the same rule, and the two call shapes that
// reach this line (the loader and the external COMMAND dispatch) need no shared build result to be
// correct.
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

// pluginServedLine is THE one place a plugin's SERVED-ARTIFACT identity is rendered — the
// run-log answer to "which bytes actually executed?" for a plugin the loader connected.
//
// The ref-resolution line alone (Resolved @github.com/... -> vTAG) cannot answer it: it names a
// tag, not the tree or the binary that served the verbs, so a run whose verbs came from a
// DIFFERENT build looked identical to a correct one. Reading the truth out of the binary
// afterwards was the only recourse, and by then the run was spent.
//
//	override — the plugin's REPO is served from a local CHARLY_REPO_OVERRIDE tree: the override
//	           OUTRANKS a baked binary, and overrideRoot names the tree that served the build
//	baked    — a prebuilt provider binary (bake_plugin:, or $CHARLY_PLUGIN_DIR)
//	else     — host-built from the plugin candy's own source dir (the cache path keyed by it)
//
// overrideRoot arrives as DATA from the loader seam (spec.ProjectLoader.RepoOverrideDir, asked
// by resolvePluginBinary through requireProjectLoader) — there is deliberately NO core re-parse
// of the env var here. loaderkit.RepoOverrideDir is its ONE implementation and charly core may
// not import the sdk (import_purity_test.go forbids ANY sdk import in the host); #587's first
// arm re-parsed the env to answer this same question, which is why it was withdrawn and routed
// to this wave. The seam is the clean replacement, and the override is asked about the plugin's
// REPO (pluginRepoPath) rather than inferred from a directory-path prefix.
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

// reportPluginServed prints the provenance line for a plugin the loader is about to connect.
// srcDir == "" is the source-less case (a baked binary is all there is); otherwise the binary is
// baked iff it is the baked search's own hit for this ref. overrideRoot is the root
// resolvePluginBinary got back from the seam ("" when no override applied).
func reportPluginServed(ref, srcDir, bin, overrideRoot string) {
	fmt.Fprintln(os.Stderr, pluginServedLine(ref, srcDir, bin, overrideRoot, srcDir == "" || bin == bakedPluginBinary(ref)))
}

// pluginRepoPath returns the REMOTE repo a plugin candy's source: declaration names — the
// repoPath key a CHARLY_REPO_OVERRIDE entry matches on — or "" when the source names no remote
// repo (a local candy dir, whose plugins no override can apply to).
//
// The key MUST be the exact string the override LHS is normalized to, or the seam is never asked
// and a local override silently fails to outrank a baked binary (the bug class this seam exists
// to close). loaderkit normalizes a bare "owner/repo" LHS by prefixing github.com
// (normalizeOverrideRepoPath — the same auto-prefix rule as spec.NormalizeRepoSpec), so a candy
// SOURCE written in that SHORT form (owner/repo, optionally with a candy sub-path) names
// github.com/owner/repo and not "".
//
// spec.ParseRemoteRef is the canonical REF parse charly core already uses
// (host_build_remote_image_resolve.go); it is NOT the env parse R3 forbids duplicating — that
// stays loaderkit's one copy, reached through the seam below — and spec.NormalizeRepoSpec is the
// exported implementation of the auto-prefix rule, so the short form is normalized by the rule
// loaderkit's LHS normalization mirrors rather than by a second, divergent copy of it.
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

// collectReferencedPluginWords returns the COMPLETE set of plugin words the work at
// hand can reference, so loadProjectPlugins host-builds + connects ONLY the plugins
// it actually needs (perf-scoping). It unions every reference SITE:
//   - every candy's `external_builder:` selection (the BUILDER leg);
//   - every Op.Plugin across every candy PLAN step (the verb/step legs — all steps,
//     not just run:, so a build-emit run verb AND a deploy/runtime check verb count);
//   - every Op.Plugin across every box PLAN step (a box may author a plugin check
//     verb directly, baked into ai.opencharly.description and run at check live);
//   - the caller-supplied `extra` words (a deploy's substrate kind + the inline
//     Op.Plugin words in its FLATTENED bed plan — see deployNodePluginContext).
//
// The EXTERNALIZED detection-builders (cargo/npm/pixi/aur) are NOT collected here: their
// build-time multi-stage opResolve leg (C10) AND their deploy-time opCollectContext/
// opReverse legs are connected PRECISELY + on-demand at the moment of first Invoke, via
// InvokeProvider's own connectPluginByWordRef fallback carrying the builder's canonical ref
// (ops.InvokeProviderOpts.ExtraRef — one fallback, not a separate host-side pre-pass). Either
// way the
// connect is scoped to the builders actually detected + distro-gated — NOT surfaced across an
// entire box scan, which over-built unrelated builder plugins (e.g. aur on a fedora deploy).
//
// Word-keyed + class-AGNOSTIC by design: a plugin candy loads iff ANY of its provided
// words is in this set (pluginProvidesReferencedWord), regardless of class. Over-load
// (a matched-but-unused word) is harmless — the idempotency guard + a connect for an
// undispatched word — while under-load (a MISSED reference) breaks the verb/builder/
// substrate at dispatch, so collection errs toward INCLUDE: every enumerated site is
// unioned, and when in doubt a word is added rather than filtered.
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
	// addStep references a step's verb word (D-VERB-5: a check step carries exactly one verb).
	// A verb whose plugin candy is not declared as a plugin: word still has to connect for the
	// perf-scoping to load the candy serving it. Over-load safe: a compiled-in verb's candy is
	// already registered; a non-plugin verb has no candy.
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

// deployNodePluginContext resolves the deploy/bed node named `name` in the project at
// `dir` ONCE (the SAME project-deploy loader the deploy walker uses) and returns the
// two plugin-loading inputs the check runner (resolveCheckRunnerContext) and the deploy
// path (loadDeployPlugins) both need (R3 — one helper, both paths):
//
//   - addCandy: the deploy's `add_candy:` refs. The project candy scan
//     (projectLoad.scanCandies) collects only IMAGE-closure candies (CollectRemoteRefs
//     walks base/builder/require edges); add_candy candies are NOT in that set, so both
//     callers feed these to projectLoad.scanCandies' ExtraCandyRefs to fetch them.
//   - refWords: the plugin WORDS the node references DIRECTLY — its substrate kind (an
//     external deploy-substrate plugin word, e.g. `exampledeploy`) + every inline
//     Op.Plugin in its FLATTENED plan. flattenVenuesByPosition hoists member/nested steps
//     into the root node.Plan, so this ONE walk covers the whole bed including members
//     (e.g. a `spice:` check verb authored inline). These scope loadProjectPlugins to
//     the plugins the deploy actually dispatches — caught here because they appear in
//     NEITHER a candy plan NOR a box plan (over-load safe, never under-load).
//
// Best-effort: (nil, nil) on any load failure or unknown name (the caller still
// collects candy + box references; a genuinely missing reference fails loudly at
// dispatch, never silently mis-deploys).
// templateCandyRefs returns the `candy:` refs a `from:` template chain declares, following
// further `from:` links (a local template may itself come from another), cycle-guarded. A `from:`
// that names no LOCAL template (a vm/pod/box reference) yields nothing: those closures are not a
// candy list.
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

// resolveDeployNodeByPath resolves a (possibly DOTTED) deploy name to its DeployNode,
// descending MemberByName over the ONE ordered member tree for each dotted segment (the SAME
// nested-tree shape ResolveDeployChain walks — spec/exec.ResolveDeployChain uses the identical
// MemberByName descent). A bare name is the top-level entry; a dotted name
// (root.child[.grandchild…]) is the nested child the bed runner deploys via `charly deploy
// add <root>.<child>`. A leading "vm:" is stripped first via spec.SplitVmAddress (RCA #8/#9,
// FINAL/K5 unit 6a, live-probe-caught) — the SAME legacy-vm CLI-addressing convention
// resolveDelNode / spec.VmNameFromDeployName already honor elsewhere (`charly deploy del vm:<name>`
// / `vm:<parent.child>`): without stripping it, `tree["vm:"+parts[0]]` never matches (the tree
// is keyed by the plain name), so a "vm:"-prefixed dotted address silently resolved to
// nothing here — deployNodePluginContext (this function's one caller) then collected ZERO
// referenced plugin words for the deploy, and its substrate provider was never connected by
// loadDeployPlugins. resolveDelNode's OWN "vm:"-prefix shortcut masked the miss (it returns a
// synthetic Target-only placeholder without touching the tree at all), so the del RESOLVED
// fine while the CONNECT silently failed — the gap surfaced only later, when dispatch needed
// the never-connected provider. Returns false when any segment is absent.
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

// addDeclaredDeployPluginWords adds the provider words of every PLUGIN candy the deployment
// DECLARES to the connect's reference set (opencharly/charly#1131).
//
// WHY THIS EXISTS. collectReferencedPluginWords scopes the connect to words a PLAN STEP
// references. That is the right question for a word the registry will DISPATCH — and the wrong one
// for a deploy, whose venue ALSO dispatches through a SHELL no prescan can read:
// `charly firecracker image build` inside a `command:` step references no plan word at all.
// MEASURED: a deployment composing plugin-firecracker never connected it, so the plugin tree a
// step was told to deliver could not name it, and the step refused — correctly, because the set it
// was handed was INCOMPLETE. The step's own fill-first refusal is what made the gap visible
// instead of delivering a tree missing a member.
//
// A deploy's candy list IS its intent: the deployment declares the candies it carries, so the
// plugin candies among them are served. Three bounds keep this from becoming "every plugin in the
// project":
//   - ONLY the refs the deploy node declares — its `add_candy:` plus a `from:` template's `candy:`
//     list (the loader merges it into that same list) plus its nested children, which is exactly
//     the `extra` slice the scan already received;
//   - ONLY candies carrying a `plugin:` block, so a non-plugin candy gains no build;
//   - ONLY out-of-tree sources (a compiled-in plugin is already served in-proc).
//
// Over-load is harmless here — an unconsumed connect costs one content-addressed, cached build —
// while under-load is not, because a step that delivers a plugin tree must receive a COMPLETE set
// or refuse.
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

// pluginAlreadyConnected reports whether an out-of-tree plugin candy is ALREADY served,
// so an out-of-process re-load would contribute NOTHING and is skipped (the idempotency
// guard; loadProjectPlugins runs on every connect path in one process).
//
// A candy is already served iff (a) ANY declared word is registered from the SAME
// source — loadPluginUnit connects a unit's providers ATOMICALLY, so one same-source
// word proves the source is loaded, and a candy scanned under two keys (short name +
// source-keyed) is idempotent even when its `providers:` list declares a word its served
// unit does not actually register (e.g. candy/plugin-mcp's `command:mcp`), or (b) EVERY
// declared word is a compiled-in word (originBuiltin → served in-proc, nothing to load).
//
// The rule is PER WORD, never a whole-candy "any one builtin" — a candy may declare SOME
// compiled-in words and SOME of its OWN (e.g. candy/plugin-kubevirt: `kind:kubevirt` is
// compiled into candy/plugin-substrate, while `verb:kubevirt` / `deploy:kubevirt` /
// `command:kubevirt` are this candy's own). A whole-candy "any one builtin ⇒ skip" rule
// silently DROPPED those own capabilities — `kubevirt:` then resolved "no provider
// registered for plugin verb". So a candy with at least one not-yet-served word loads.
//
// Returns an error for a word registered from a DIFFERENT non-builtin origin — a genuine
// word→two-providers collision (the register backstop).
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
		// COEXIST SWITCH, per word: a word already registered as a COMPILED-IN plugin
		// (origin "builtin") is served in-proc — the out-of-process load contributes
		// nothing for THIS word. A candy ALL of whose declared words are builtin is fully
		// compiled in → skip (allDeclaredCovered stays true).
		if origin == originBuiltin {
			continue
		}
		if origin != source {
			return false, fmt.Errorf("plugin %q provider %s collides with one already registered from %q", name, providerKey(class, word, parent), origin)
		}
		// Already registered from THIS source: loadPluginUnit connects a candy's units
		// ATOMICALLY, so one same-source word proves the source is loaded → skip. This
		// also makes a candy scanned under TWO keys (short name + source-keyed) idempotent
		// even when its `providers:` list declares a word its served unit does not actually
		// register (e.g. candy/plugin-mcp's `command:mcp`): the served `verb:mcp` proves
		// the load, and the re-load that would otherwise collide on `verb:mcp` is skipped.
		loaded = true
	}
	if loaded {
		return true, nil
	}
	return allDeclaredCovered, nil
}

// pluginScopedOut records out-of-tree plugin candies that loadProjectPlugins SKIPPED because
// none of their providers was referenced by the resolved work (the perf-scoping skip). Keyed
// by provKey(class, word) → candy name.
//
// It exists so an unresolved dispatch can distinguish "charly decided not to load it" from
// "the plugin is broken". Those are opposite problems with opposite fixes, and without this
// record they produce the same message.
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

// explainUnresolvedPluginWord renders the failure for a plugin word that resolved to no
// provider, naming the CAUSE rather than only the symptom. `parent` is the command parent
// for a nested-command miss (empty otherwise), so the identity key matches the one the
// registry and the baked manifests use.
//
// Four different situations reach this point and are distinguishable:
//
//   - a project candy declares the word but perf-scoping dropped it (charly never loaded it),
//   - the word is in a `.providers` manifest but its binary is missing,
//   - the word is in no manifest on the search path at all,
//   - the search path itself is empty ($CHARLY_PLUGIN_ONLY=1 with no $CHARLY_PLUGIN_DIR).
//
// The bare "no provider registered" message reads as "the plugin is broken", when the common
// cause is "charly never looked where the plugin is" or "charly chose not to load it".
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

// worktree plugin loading: see plugin_loader.go
