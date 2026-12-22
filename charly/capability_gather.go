package main

// capability_gather.go gathers what a node can see (D-CAP-3) and calls `needsolver.Resolve`, which decides
// which provide a need is bound to in the set it is given.
//
// A capability type no authored key provides raises ErrNoProvideSurface. An unbound need is an error that names
// what was searched (D-CAP-3), so a search that cannot happen is never reported as one that found nothing.

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/opencharly/spec/needsolver"
	"github.com/opencharly/spec/spec"
)

// ErrNoProvideSurface is the refusal: this capability type has no authored provide surface, so the
// gatherer cannot search for one. It is NOT ErrUnbound — that would claim a search happened.
type ErrNoProvideSurface struct {
	Type string

	// WantedBy names the node whose need raised this, so the error points at the author to fix.
	WantedBy string
}

func (e *ErrNoProvideSurface) Error() string {
	return fmt.Sprintf(
		"capability type %q has no authored provide surface: nothing can author a provide for it yet "+
			"(schema/capability.cue declares the row; no authored key writes one), so the "+
			"need authored by %s cannot be searched for at all",
		e.Type, e.WantedBy)
}

// provideSurface collects the provides a stack member offers for ONE capability type.
type provideSurface struct {
	// collect returns the provides of `candy` for this type, or nil when it offers none. The
	// caller has already decided the type HAS a surface (it is in provideSurfaces).
	collect func(candy spec.Candy) []needsolver.Provide
}

// provideSurfaces is the table. A type absent from it cannot be gathered from: `env` is the one
// type with an authored provide surface today (`env_provide:`), and the rest are refused by name.
var provideSurfaces = map[string]provideSurface{
	"env": {collect: func(candy spec.Candy) []needsolver.Provide {
		names := make([]string, 0, len(candy.EnvProvides))
		for name := range candy.EnvProvides {
			names = append(names, name)
		}
		sort.Strings(names)
		out := make([]needsolver.Provide, 0, len(names))
		for _, name := range names {
			out = append(out, needsolver.Provide{
				Capability: needsolver.Capability{Type: "env", Name: name},
				Origin:     "candy:" + candy.Name,
			})
		}
		return out
	}},
}

// GatherStackCapabilities is A-0's entry point: it gathers every need and use authored by `owner`
// (a candy name) and resolves them against the provides of the stack members `visible` from it.
// The RESULT is the recorded need→provide map — the thing a type owner's `bind` will read
// `provided_by` from.
func GatherStackCapabilities(owner string, models map[string]spec.Candy, visible map[string]bool) ([]needsolver.Binding, error) {
	self, ok := models[owner]
	if !ok {
		return nil, fmt.Errorf("capability gather: %q is not in the resolved stack", owner)
	}

	// Wants: the owner's own `need:` and `use:` entries (a candy's own entries are bound
	// first; D-CAP-6's union across the deployment is the CALLER's to assemble, and arrives
	// here as one owner at a time).
	wants, err := wantsOf(owner, self.Need, needsolver.Need)
	if err != nil {
		return nil, err
	}
	uses, err := wantsOf(owner, self.Use, needsolver.Use)
	if err != nil {
		return nil, err
	}
	wants = append(wants, uses...)
	if len(wants) == 0 {
		return nil, nil
	}

	// The refusal comes FIRST, before any provide is gathered -- but it applies to `need:` wants
	// ONLY, and that asymmetry is D-CAP-1's, not a convenience:
	//
	//   "a `need:` must be bound and FAILS THE LOAD when it is not; a `use:` is bound when a
	//    provide exists and takes its `default:`, or GOES WITHOUT, otherwise."
	//
	// A `use:` of a type with no provide surface is the "goes without" case: it is RECORDED as
	// unbound (D-CAP-3) and the deployment proceeds. Raising here made a legitimate fallback
	// fatal, which is a worse failure than the silence this refusal exists to prevent.
	for _, w := range wants {
		if w.Strength != needsolver.Need {
			continue // a `use:` falls back; it never fails the load
		}
		if _, ok := provideSurfaces[w.Type]; !ok {
			return nil, &ErrNoProvideSurface{Type: w.Type, WantedBy: "candy:" + owner}
		}
	}

	// Provides: those of the stack only. What the registry provides, for role words and apis, and what the
	// grant of the deployment's driver provides, for host capabilities (D-CAP-2), are NOT supplied yet, and
	// `visible` must therefore be a SUBSET of `models` -- a caller who adds a registry or grant name gets the
	// "not in the resolved stack" error below, not a gathered provide.
	//
	// When rows 4-5 arrive they carry entries that are not candy members, so this loop will need
	// to tell the two apart: a candy name must resolve in `models`, a registry or grant entry must
	// not. Stating that here rather than leaving it to be discovered is the point -- a comment that
	// walks a caller into an error is the same defect this function exists to prevent. Gathered in sorted order so an
	// ambiguous error names both providers in stack order.
	members := make([]string, 0, len(visible))
	for name := range visible {
		members = append(members, name)
	}
	sort.Strings(members)

	// The provide TYPES to collect, as a SET. Collecting inside the want loop would gather a
	// member's provides once per want, so two env needs both provided by one candy would count
	// that candy's provide twice and Resolve would report a FALSE ErrAmbiguous naming
	// "(candy:prov, candy:prov)" -- an error that blames the tree for the gatherer's arithmetic.
	// One distinct type, one collection, regardless of how many wants share it.
	// Only types that HAVE a surface are collected. A `use:` of a surface-less type survives the
	// refusal above (D-CAP-1: it goes without), so its type reaches this loop -- and the zero
	// value of provideSurface has a NIL `collect`, so including it would panic on the call rather
	// than record the unbound use. The surface check is the same one the refusal makes, from the
	// other side.
	provTypes := make([]string, 0, len(provideSurfaces))
	seen := map[string]bool{}
	for _, w := range wants {
		if _, hasSurface := provideSurfaces[w.Type]; !hasSurface {
			continue
		}
		if !seen[w.Type] {
			seen[w.Type] = true
			provTypes = append(provTypes, w.Type)
		}
	}
	sort.Strings(provTypes)

	var provides []needsolver.Provide
	for _, name := range members {
		m, ok := models[name]
		if !ok {
			return nil, fmt.Errorf("capability gather: visible member %q is not in the resolved stack "+
				"(8.2 rows 4-5 -- the registry and the grant -- are not supplied yet, so `visible` must be a "+
				"subset of the resolved stack)", name)
		}
		for _, t := range provTypes {
			provides = append(provides, provideSurfaces[t].collect(m)...)
		}
	}

	return needsolver.Resolve(wants, provides)
}

// gatheredCapabilityTypes is every capability type a stack member can provide to another, in the order
// they are gathered. A host capability is the grant's to provide, and a role word the registry's.
var gatheredCapabilityTypes = []string{"env", "parameter", "secret", "endpoint", "network", "harness"}

// wantsOf returns what one candy's `need:` or `use:` asks the solver for. A need must be bound, a use
// goes without when nothing provides it (D-CAP-1).
func wantsOf(owner string, written map[string]any, strength needsolver.Strength) ([]needsolver.Want, error) {
	entries, err := capabilityEntries(written)
	if err != nil {
		return nil, fmt.Errorf("candy %q: %w", owner, err)
	}
	var out []needsolver.Want
	for _, t := range gatheredCapabilityTypes {
		for _, name := range slices.Sorted(maps.Keys(entries[t])) {
			out = append(out, needsolver.Want{
				Capability: needsolver.Capability{Type: t, Name: name},
				Strength:   strength,
				Authored:   "candy:" + owner,
			})
		}
	}
	return out, nil
}

// capabilityEntries reads an open need, use or provide: its entries by name, by capability type. Their
// shapes belong to the plugins that define the types (D-SCH-12), so an entry stays undecoded.
func capabilityEntries(written map[string]any) (map[string]map[string]json.RawMessage, error) {
	body, err := json.Marshal(written)
	if err != nil {
		return nil, err
	}
	var entries map[string]map[string]json.RawMessage
	return entries, json.Unmarshal(body, &entries)
}
