package main

// link_defaults.go — the defaults chain of DESIGN §14.5, resolved by ONE function in core's linker
// (D-DEF-3) before any plugin sees a node.
//
// The document steps of the chain are the local document's `default:` over the project document's
// (D-CANDY-10: "the local document's `default:` overrides the project document's, so a repository
// declares where it publishes and a machine may redirect it"). linkDocumentDefaults applies them to
// the walk envelope (spec.LoadedProject): every document's `default:` is replaced by the effective
// one, on the root project and on every mounted namespace. It runs in hostWalkProject, the walk
// leg that BOTH core's own loads and every plugin's executor-driven load
// (loaderkit.LoadUnifiedViaExecutor → HostBuild("loader-walk")) pass through, so a plugin reads
// the resolved `cfg.Default` and keeps no precedence chain of its own. It runs on the ENVELOPE, not
// on the materialized tree, because the materialized-tree cache keys on the envelope's content: a
// changed local `default:` then re-keys the cache instead of being served the previous tree (the
// same reason the embedded-defaults digest is stamped there).
//
// mergeDefaultStep is the generic merge D-DEF-3 names: it follows the value's shape — maps merge
// per key, lists of named entries (every element a map with a `name`) merge per name, any other
// value is replaced, and an explicit `null` clears what a less specific step supplied (D-DEF-5).
// It names no kind, verb or capability word (D-CORE-2).
//
// expandEntryDefaults applies the entry default of a named-entry map (D-DEF-4) and, for a map the
// schema marks with @covers, expands it over the declarations the map covers (D-DEF-6): a declared
// name the map does not itself name becomes an entry carrying the default's fields alone. The
// declared set comes from the composed stack (the `from:`/`image:` origin and the candies it
// composes) and the marking comes from spec.FieldCovers, so the words stay in the schema
// (D-CORE-2).

// defaultKey is the directive every document step of the chain is written under (D-DEF-1).
const defaultKey = "default"

// mergeDefaultStep merges a more specific step over a less specific one by the value's shape
// (D-DEF-3). base and over are generic decoded values (map[string]any, []any, scalars); a key
// present in over with a nil value is an explicit `null` and clears base's value (D-DEF-5).
func mergeDefaultStep(base, over any) any {
	overMap, overIsMap := over.(map[string]any)
	baseMap, baseIsMap := base.(map[string]any)
	if overIsMap && baseIsMap {
		out := make(map[string]any, len(baseMap)+len(overMap))
		for k, v := range baseMap {
			out[k] = v
		}
		for k, v := range overMap {
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = mergeDefaultStep(baseMap[k], v)
		}
		return out
	}
	overList, overIsList := over.([]any)
	baseList, baseIsList := base.([]any)
	if overIsList && baseIsList && namedEntries(overList) && namedEntries(baseList) {
		return mergeNamedEntries(baseList, overList)
	}
	return over
}

// namedEntries reports whether every element of l is a map carrying a string `name` — a list of
// named entries, merged per name.
func namedEntries(l []any) bool {
	if len(l) == 0 {
		return false
	}
	for _, e := range l {
		m, ok := e.(map[string]any)
		if !ok {
			return false
		}
		if _, ok := m["name"].(string); !ok {
			return false
		}
	}
	return true
}

// mergeNamedEntries merges over's entries into base's per name: an entry over names merges onto
// base's entry of that name in place, and an entry base lacks is appended in over's order.
func mergeNamedEntries(base, over []any) []any {
	out := make([]any, len(base))
	copy(out, base)
	index := make(map[string]int, len(base))
	for i, e := range base {
		index[e.(map[string]any)["name"].(string)] = i
	}
	for _, e := range over {
		name := e.(map[string]any)["name"].(string)
		if i, ok := index[name]; ok {
			out[i] = mergeDefaultStep(out[i], e)
			continue
		}
		index[name] = len(out)
		out = append(out, e)
	}
	return out
}

// isInstanceOf reports whether a deployment of kind child naming a deployment of kind source is an
// instance of it (D-DEP-9): a `pod` or `vm` of a `pod` or `vm`, a `kubernetes` of a `kubernetes`.
func isInstanceOf(child, source string) bool {
	machine := func(kind string) bool { return kind == "pod" || kind == "vm" }
	return (machine(child) && machine(source)) || (child == "kubernetes" && source == "kubernetes")
}

// withoutIdentityBound returns body without the values D-DEP-9 leaves an instance's own: a
// publication's pinned host port, the realized placement (`host`, `type`) of a mount that names no
// volume (its implicit volume node), and a cluster's kube context, kubeconfig file and the host
// port of each node's mapped port. Every other key, and an `auto` publication port, is inherited.
func withoutIdentityBound(body map[string]any) map[string]any {
	out := make(map[string]any, len(body))
	for k, v := range body {
		switch k {
		case "kubeconfig_context", "kubeconfig":
			continue
		case "publish":
			out[k] = mapEntries(v, func(entry map[string]any) map[string]any {
				if _, pinned := entry["port"].(float64); !pinned {
					return entry
				}
				return withoutKey(entry, "port")
			})
		case "mount":
			out[k] = mapEntries(v, func(entry map[string]any) map[string]any {
				if name, ok := entry["name"].(string); ok && name != "" {
					return entry
				}
				return withoutKey(withoutKey(entry, "host"), "type")
			})
		case "node":
			out[k] = mapEntries(v, func(entry map[string]any) map[string]any {
				port, ok := entry["port"].(map[string]any)
				if !ok {
					return entry
				}
				cp := make(map[string]any, len(entry))
				for ek, ev := range entry {
					cp[ek] = ev
				}
				cp["port"] = withoutKey(port, "host")
				return cp
			})
		default:
			out[k] = v
		}
	}
	return out
}

// mapEntries applies f to every map-valued entry of v when v is a map, and returns v otherwise.
func mapEntries(v any, f func(map[string]any) map[string]any) any {
	entries, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(entries))
	for name, raw := range entries {
		if entry, isMap := raw.(map[string]any); isMap {
			out[name] = f(entry)
			continue
		}
		out[name] = raw
	}
	return out
}

// expandEntryDefaults applies D-DEF-4 and D-DEF-6 inside a resolved node: in a map of named
// entries (every value a mapping), the reserved key `default` is the entry default — its
// fields apply to every entry that does not name them — and is then removed, so a plugin
// never sees an entry named `default`. In a map the schema marks as covering a declaration
// (spec.FieldCovers, D-DEF-6), a declared name the map does not itself name becomes an
// entry carrying the default's fields alone; an explicitly authored entry still wins,
// because the default is merged UNDER it.
func expandEntryDefaults(body map[string]any, declared map[string]map[string]bool) {
	for field, v := range body {
		entries, ok := v.(map[string]any)
		if !ok {
			continue
		}
		entryDefault, ok := entries[defaultKey].(map[string]any)
		if !ok || !isNamedEntryMap(entries) {
			continue
		}
		// D-DEF-6: a marked map covers its declarations; an unmarked map covers nothing.
		for name := range declared[field] {
			if name == defaultKey {
				continue
			}
			if _, present := entries[name]; present {
				continue // an explicitly authored entry wins
			}
			entries[name] = cloneDefaultValue(entryDefault)
		}
		for name, entry := range entries {
			if name == defaultKey {
				continue
			}
			entries[name] = mergeDefaultStep(entryDefault, entry)
		}
		delete(entries, defaultKey)
	}
}

// isNamedEntryMap reports whether every entry (besides the reserved `default`) is a mapping — the
// shape of a map of named entries (publish:, mount:), never a scalar map such as env:.
func isNamedEntryMap(entries map[string]any) bool {
	for name, v := range entries {
		if name == defaultKey {
			continue
		}
		if _, ok := v.(map[string]any); !ok {
			return false
		}
	}
	return true
}

func withoutKey(m map[string]any, key string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if k == key {
			continue
		}
		out[k] = v
	}
	return out
}

// cloneDefaultValue deep-copies the generic decoded values the chain merges, so a resolution that
// rewrites a nested map (the entry-default expansion) never mutates a step shared with another
// node.
func cloneDefaultValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, vv := range t {
			out[k] = cloneDefaultValue(vv)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, vv := range t {
			out[i] = cloneDefaultValue(vv)
		}
		return out
	default:
		return v
	}
}
