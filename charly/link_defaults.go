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

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

// defaultKey is the directive every document step of the chain is written under (D-DEF-1).
const defaultKey = "default"

// localDocumentDefault reads the local document's `default:` — the machine's step of the chain.
// present=false means the document is absent or carries no `default:`; a present document that
// does not parse is an error, so a broken machine setting is never silently skipped.
func localDocumentDefault() (step any, present bool, err error) {
	path, err := spec.DefaultDeployConfigPath()
	if err != nil {
		return nil, false, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading the local document %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("parsing the local document %s: %w", path, err)
		}
		if v, ok := doc[defaultKey]; ok {
			return v, true, nil
		}
	}
}

// linkDocumentDefaults resolves the document steps of the defaults chain on the walk envelope:
// each project's (root and every mounted namespace) effective `default:` is its own document
// `default:` with the local document's merged over it. A project whose documents and the local
// document carry no `default:` is left untouched.
func linkDocumentDefaults(lp *spec.LoadedProject) error {
	local, present, err := localDocumentDefault()
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	return linkProjectDefaults(lp, local)
}

// linkProjectDefaults writes the effective `default:` into lp's ROOT document and recurses into its
// definition-mounted namespaces (a reference mount is the same project already linked where it is
// defined). The project's own step is the first document, in walk order, whose `default:` is not
// null — the value the root-wins document merge keeps — so writing the effective value into the
// root document makes the merge keep it.
func linkProjectDefaults(lp *spec.LoadedProject, local any) error {
	if len(lp.Docs) > 0 {
		var project any
		for i := range lp.Docs {
			v, ok, err := directiveValue(lp.Docs[i].Directives, defaultKey)
			if err != nil {
				return fmt.Errorf("%s: %w", lp.Docs[i].SrcLabel, err)
			}
			if ok && v != nil {
				project = v
				break
			}
		}
		effective := mergeDefaultStep(project, local)
		if effective == nil {
			// An explicit `default: null` in the local document clears the whole project step;
			// an empty partial keeps the root document's value winning the merge.
			effective = map[string]any{}
		}
		out, err := setDirective(lp.Docs[0].Directives, defaultKey, effective)
		if err != nil {
			return fmt.Errorf("%s: %w", lp.Docs[0].SrcLabel, err)
		}
		lp.Docs[0].Directives = out
	}
	for _, nm := range lp.Namespaces {
		if nm == nil || nm.Ref {
			continue
		}
		if err := linkProjectDefaults(&nm.Project, local); err != nil {
			return err
		}
	}
	return nil
}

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

// directiveValue decodes one directive of a document's raw directive mapping. ok=false means the
// document does not carry the key.
func directiveValue(directives []byte, key string) (value any, ok bool, err error) {
	if len(bytes.TrimSpace(directives)) == 0 {
		return nil, false, nil
	}
	var m map[string]any
	if err := yaml.Unmarshal(directives, &m); err != nil {
		return nil, false, fmt.Errorf("decoding directives: %w", err)
	}
	value, ok = m[key]
	return value, ok, nil
}

// setDirective writes key: value into a document's raw directive mapping, editing the YAML node
// tree so every other directive keeps its exact form (import and discover carry custom decoders).
func setDirective(directives []byte, key string, value any) ([]byte, error) {
	var valueNode yaml.Node
	if err := valueNode.Encode(value); err != nil {
		return nil, fmt.Errorf("encoding %s: %w", key, err)
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(directives)) > 0 {
		if err := yaml.Unmarshal(directives, &doc); err != nil {
			return nil, fmt.Errorf("decoding directives: %w", err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("directives are not a mapping")
	}
	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			root.Content[i+1] = &valueNode
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &valueNode)
	}
	return yaml.Marshal(&doc)
}
