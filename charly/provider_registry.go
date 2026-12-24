package main

import (
	"fmt"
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
	origins map[string]string // key → where the provider comes from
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
		// A verb word that equals a step arm key or intent keyword could
		// never be a check step's verb (the one key the arm does not own), so
		// registering one is a hard error at the source.
		if authoredOpFieldSet[word] {
			return fmt.Errorf("provider verb word %q collides with a step keyword or arm key — a check step could never dispatch it; pick a non-colliding word", word)
		}
	}
	// The key has the parent of a command, so `charly box feature` and `charly feature` are two providers.
	k := providerKey(class, word, commandParentOf(p))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byKey[k]; dup {
		return fmt.Errorf("provider %s already registered (origin %s) — refusing duplicate from %s",
			k, r.origins[k], origin)
	}
	r.byKey[k] = p
	r.origins[k] = origin
	return nil
}

// originBuiltin is the origin of a provider of this binary.
const originBuiltin = "builtin"

// RegisterBuiltinProvider is called from init() for an in-process built-in. It
// panics on conflict (a startup invariant, like the bijection gate) — a built-in
// duplicate is a programming error, caught at start.
func RegisterBuiltinProvider(p Provider) {
	if err := providerRegistry.register(p, originBuiltin); err != nil {
		panic("RegisterBuiltinProvider: " + err.Error())
	}
}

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
