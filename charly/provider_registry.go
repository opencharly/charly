package main

import (
	"fmt"
	"io"
	"sort"
	"sync"
)

// providerRegistry is the one registry of providers in this process.
var providerRegistry = newRegistry()

// Registry maps (class, reserved-word) → Provider. Keyed by both because a word
// may exist in two classes (e.g. "kubernetes" is both a kind and a verb).
type Registry struct {
	mu      sync.RWMutex
	byKey   map[string]Provider
	origins map[string]string // key → "builtin" | "github.com/org/repo@tag" | "local:<bin>"
	closers []io.Closer       // plugin connections, closed by Close()
}

func newRegistry() *Registry {
	return &Registry{byKey: map[string]Provider{}, origins: map[string]string{}}
}

// provKey is providerKey without a parent command.
func provKey(c ProviderClass, word string) string { return providerKey(c, word, "") }

// providerIdentity renders a provider's registry IDENTITY from its own declared
// class/word/parent — the key every map and diagnostic must use so a nested command and
// its top-level same-word twin never collide.
func providerIdentity(p Provider) string {
	return providerKey(p.Class(), p.Reserved(), commandParentOf(p))
}

// commandParentOf returns the command that a provider's command stands under, or "" for one at the top.
func commandParentOf(p Provider) string {
	if p.Class() != ClassCommand {
		return ""
	}
	if ncp, ok := p.(interface{ CommandParent() string }); ok {
		return ncp.CommandParent()
	}
	return ""
}

// register adds one provider. It refuses an unknown class, and a word of a class that is taken.
func (r *Registry) register(p Provider, origin string) error {
	class, word := p.Class(), p.Reserved()
	if !providerClasses[class] {
		return fmt.Errorf("provider %q: unknown class %q", word, class)
	}
	if word == "" {
		return fmt.Errorf("provider (class %q): empty reserved word", class)
	}
	if class == ClassVerb {
		// A plugin verb word that equals a step arm key or intent keyword could
		// never be a check step's verb (the one key the arm does not own), so
		// registering one is a hard error at the source.
		if authoredOpFieldSet[word] {
			return fmt.Errorf("provider verb word %q collides with a step keyword or arm key — a check step could never dispatch it; pick a non-colliding word", word)
		}
	}
	// Registry uniqueness keys by the provider's declared IDENTITY — providerKey(class,
	// word, parent), where parent comes from the declared CommandParent (the wire
	// ProvidedCapability.command_parent, or the manifest's three-segment
	// `command:<word>:<parent>` form). A nested command and its top-level same-word twin
	// are therefore two distinct, unambiguous identities (command:feature:box vs
	// command:feature) with NO collision to disambiguate: there is no parking, no
	// relocation, no order-dependence. Every non-nested registration keys exactly as
	// before. A true duplicate — the same identity twice — is rejected here (fail-fast).
	k := providerKey(class, word, commandParentOf(p))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byKey[k]; dup {
		// The same source twice, or a word that a provider of this binary serves already, is no conflict: the first
		// registration stays.
		if origin != originBuiltin && (r.origins[k] == originBuiltin || r.origins[k] == origin) {
			return nil
		}
		return fmt.Errorf("provider %s already registered (origin %s) — refusing duplicate from %s",
			k, r.origins[k], origin)
	}
	r.byKey[k] = p
	r.origins[k] = origin
	return nil
}

// registeredOrigin reports the origin a provider IDENTITY is registered from, if any. It
// lets a caller make a same-origin re-load IDEMPOTENT (skip the whole
// build+connect+schema-append+register) while still surfacing a different-origin
// collision — WITHOUT touching register, which stays the fail-fast bijection backstop.
// Returns ("", false) for an unregistered identity.
func (r *Registry) registeredOrigin(class ProviderClass, word, parent string) (string, bool) {
	k := providerKey(class, word, parent)
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.origins[k]
	return o, ok
}

// originBuiltin is the registry origin tag for an in-process provider compiled into
// charly (RegisterBuiltinProvider).
const originBuiltin = "builtin"

// RegisterBuiltinProvider is called from init() for an in-process built-in. It
// panics on conflict (a startup invariant, like the bijection gate) — a built-in
// duplicate is a programming error caught at process start.
func RegisterBuiltinProvider(p Provider) {
	if err := providerRegistry.register(p, originBuiltin); err != nil {
		panic("RegisterBuiltinProvider: " + err.Error())
	}
}

// builtinPluginUnits holds the plugin units that this binary registers at start.
var builtinPluginUnits []PluginUnit

// RegisterBuiltinPluginUnit records a plugin unit of this binary and registers its providers. It panics on a
// conflict, which is a mistake in this binary.
func RegisterBuiltinPluginUnit(u PluginUnit) {
	builtinPluginUnits = append(builtinPluginUnits, u)
	for _, p := range u.Providers {
		if err := providerRegistry.register(p, originBuiltin); err != nil {
			panic("RegisterBuiltinPluginUnit: " + err.Error())
		}
	}
}

// RegisterPluginProviders registers the providers of one plugin and keeps its connection for Close. It returns
// an error, because a plugin must not crash charly.
func (r *Registry) RegisterPluginProviders(ps []Provider, origin string, conn io.Closer) error {
	for _, p := range ps {
		if err := r.register(p, origin); err != nil {
			return err
		}
	}
	if conn != nil {
		r.mu.Lock()
		r.closers = append(r.closers, conn)
		r.mu.Unlock()
	}
	return nil
}

// resolve returns the provider for a TOP-LEVEL / uniquely-worded (class, word) — the
// two-segment identity. A nested command must be resolved with its parent
// (resolveCommand / resolveIdentity); a command word that is ONLY nested under a parent
// does not answer a bare-word lookup, because its identity includes the parent.
func (r *Registry) resolve(class ProviderClass, word string) (Provider, bool) {
	return r.resolveIdentity(class, word, "")
}

// resolveIdentity returns the provider for a full capability IDENTITY
// (providerKey(class, word, parent)). It is THE lookup every site uses: a nested command
// carries its parent, a top-level capability an empty one, and the key is unambiguous by
// construction — there is no parking, no relocation, no order dependence, and no
// bare-word fallback that could hand a nested invocation the wrong twin.
func (r *Registry) resolveIdentity(class ProviderClass, word, parent string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if p, ok := r.byKey[providerKey(class, word, parent)]; ok {
		return p, true
	}
	return nil, false
}

// resolveCommand returns the COMMAND provider for (word, parent) by its declared
// IDENTITY: providerKey(ClassCommand, word, parent). A nested invocation looks up
// `command:<word>:<parent>`; a top-level one (parent=="") looks up `command:<word>`.
func (r *Registry) resolveCommand(word, parent string) (Provider, bool) {
	return r.resolveIdentity(ClassCommand, word, parent)
}

// Typed resolvers — what the call sites use. They never branch on transport.
func (r *Registry) ResolveVerb(word string) (Provider, bool)   { return r.resolve(ClassVerb, word) }
func (r *Registry) ResolveKind(word string) (Provider, bool)   { return r.resolve(ClassKind, word) }
func (r *Registry) ResolveDeploy(word string) (Provider, bool) { return r.resolve(ClassKind, word) }

// allProviders returns every registered provider (sorted by key).
func (r *Registry) allProviders() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := make([]string, 0, len(r.byKey))
	for k := range r.byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Provider, 0, len(keys))
	for _, k := range keys {
		out = append(out, r.byKey[k])
	}
	return out
}

// Close shuts down every connected plugin (each closer stops its plugin's server). The host MUST run this on exit and on a
// shutdown signal, else the plugin servers orphan; main wires it as a deferred
// reap, an explicit post-dispatch reap, and a RegisterShutdownHook. Idempotent:
// closers are taken under the lock and nilled, so a second call is a no-op.
func (r *Registry) Close() error {
	r.mu.Lock()
	closers := r.closers
	r.closers = nil
	r.mu.Unlock()
	var firstErr error
	for _, c := range closers {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
