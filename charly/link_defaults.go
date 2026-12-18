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

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// defaultKey is the directive every document step of the chain is written under (D-DEF-1).
const defaultKey = "default"

// schemaNodeDefaultStep is the schema's own step of the defaults chain (D-DEF-3, its last step):
// each node-form field's CUE default, from the generated spec.FieldDefaults table, so the default is
// schema data and core names no field word (D-CORE-2). A row that is not JSON is an error, never a
// silently skipped step.
func schemaNodeDefaultStep() (map[string]any, error) {
	step := make(map[string]any, len(spec.FieldDefaults))
	for field, raw := range spec.FieldDefaults {
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, fmt.Errorf("schema default of %q: %w", field, err)
		}
		step[field] = v
	}
	return step, nil
}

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
// document carry no `default:` is left untouched. The returned bool reports whether a local
// document supplied a step, so the per-node pass knows the root document now carries the
// authoritative effective value.
func linkDocumentDefaults(lp *spec.LoadedProject) (bool, error) {
	local, present, err := localDocumentDefault()
	if err != nil {
		return false, err
	}
	if !present {
		return false, nil
	}
	return true, linkProjectDefaults(lp, local)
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

// maxDefaultChainDepth bounds a `from:`/candy composition walk so a malformed cycle cannot
// recurse forever; a real graph is a handful of boxes and candies deep.
const maxDefaultChainDepth = 32

// linkNodeDefaults resolves every node's fields along the per-node steps of the defaults chain
// (DESIGN §14.5, D-DEF-3) before any plugin sees it: a node's own fields over its node-level
// `default:` nearest first, over its `from:` origin (a box's `default:`, or an instance's origin
// deployment), over the `default:` of the candies the box composes nearest first, over the
// effective document `default:`, and last the schema's own default. It runs on the WALK ENVELOPE
// (spec.LoadedProject), the leg both core's own loads and every plugin's executor-driven load pass
// through (hostWalkProject), so the materialized-tree cache keys on the resolved bodies.
//
// The resolution targets every DEPLOY node (a resource kind or a deploy substrate — data-driven,
// never a kind word) and recurses into its member children, passing the parent's own `default:`
// down as the nearest node-level step. Candy and box sources are not resolved (D-DEF-2: a box's
// own fields are never defaulted); their `default:` is consumed by the deploy that composes them,
// and is stripped from the body so the closed per-kind value gate never sees it — the same way the
// document `default:` is split out of the document before any entity decode.
func linkNodeDefaults(lp *spec.LoadedProject, localPresent bool) error {
	if lp == nil {
		return nil
	}
	// Every project resolves before any source is stripped: a deployment reads the `default:` of
	// a box and candies its namespaces hold (D-VAL-9), a mount back to another project included.
	if err := resolveProjectDefaults(lp, buildDefaultsIndex(lp), localPresent); err != nil {
		return err
	}
	return stripSourceDefaults(lp)
}

// resolveProjectDefaults resolves the deploy nodes of lp and of every project it mounts, each in
// its own scope (idx and idx.namespaces).
func resolveProjectDefaults(lp *spec.LoadedProject, idx defaultsIndex, localPresent bool) error {
	schemaStep, err := schemaNodeDefaultStep()
	if err != nil {
		return err
	}
	// The schema's own default is the chain's last step (D-DEF-3): the document steps layer over it.
	docStep := mergeDefaultStep(schemaStep, projectNodeDefaultStep(lp, localPresent))
	for i := range lp.Docs {
		d := &lp.Docs[i]
		for j := range d.Project.Nodes {
			if err := resolveNodeDefaults(&d.Project.Nodes[j], idx, docStep, nil, 0); err != nil {
				return fmt.Errorf("%s: %w", d.SrcLabel, err)
			}
		}
	}
	for _, nm := range lp.Namespaces {
		if nm == nil || nm.Ref {
			continue
		}
		if err := resolveProjectDefaults(&nm.Project, idx.namespaces[nm.Alias], localPresent); err != nil {
			return err
		}
	}
	return nil
}

// stripSourceDefaults removes the consumed `default:` of every candy and box of lp and of the
// projects it mounts, before materialize's closed value gate.
func stripSourceDefaults(lp *spec.LoadedProject) error {
	for i := range lp.Docs {
		d := &lp.Docs[i]
		for j := range d.Project.Nodes {
			if err := stripCandySourceDefault(&d.Project.Nodes[j]); err != nil {
				return fmt.Errorf("%s: %w", d.SrcLabel, err)
			}
		}
	}
	// Discovered manifests are candy/box sources too.
	if err := stripDiscoveredCandyDefaults(lp.Discovered); err != nil {
		return err
	}
	for _, nm := range lp.Namespaces {
		if nm == nil || nm.Ref {
			continue
		}
		if err := stripSourceDefaults(&nm.Project); err != nil {
			return err
		}
	}
	return nil
}

// stripDiscoveredCandyDefaults strips the consumed `default:` from every candy/box node a discover
// walk returned — the main load's discovered manifests (after every deploy has resolved) and the
// discover-only ApplyDiscover path alike.
func stripDiscoveredCandyDefaults(dms []spec.DiscoveredManifest) error {
	for i := range dms {
		dm := &dms[i]
		for j := range dm.Docs {
			for k := range dm.Docs[j].Nodes {
				if err := stripCandySourceDefault(&dm.Docs[j].Nodes[k]); err != nil {
					return fmt.Errorf("%s: %w", dm.Dir, err)
				}
			}
		}
	}
	return nil
}

// stripCandySourceDefault removes a consumed `default:` from a candy/box body (recursively, so a
// nested source is covered) and leaves every other kind's `default:` field untouched.
func stripCandySourceDefault(pn *spec.ParsedNode) error {
	if pn == nil {
		return nil
	}
	if isCandySource(pn) {
		if err := stripNodeDefault(pn); err != nil {
			return err
		}
	}
	for _, ch := range pn.Children {
		if err := stripCandySourceDefault(ch); err != nil {
			return err
		}
	}
	return nil
}

// defaultsIndex maps a node name to its parsed source so a reference resolves its `default:` in
// the scope its edge names. An ORIGIN edge (`from:`, `image:`) names a box or a deployment; a
// COMPOSITION edge (`candy:`, `require:`) names a layer candy (D-CANDY-2). A box and a layer candy
// are separate name scopes — the loader folds them into its box and candy maps by its one
// box⊻layer predicate (CandyIsImage) — so a family repository may name its box for its own candy,
// and each edge finds the node of its own scope. Within a scope, explicit document entries win
// over discovered ones (the loader's explicit-entry-wins rule).
type defaultsIndex struct {
	origin nodeScope
	candy  nodeScope
	// remote holds the candies composed by a remote reference (`@github.com/<owner>/<repo>/…:<tag>`),
	// keyed by the bare reference and filled on first use: they are not part of the project, so
	// the index fetches each one the way the scan does.
	remote nodeScope
	// namespaces holds the index of each project an `import:` mounts, by its namespace.
	namespaces map[string]defaultsIndex
}

// nodeScope maps a node name to its parsed source within one reference scope.
type nodeScope map[string]*spec.ParsedNode

func buildDefaultsIndex(lp *spec.LoadedProject) defaultsIndex {
	return buildScopeIndex(lp, map[int64]defaultsIndex{}, nodeScope{})
}

// buildScopeIndex is the index of one project and of the projects it mounts. byID holds each
// walked project's index, so a mount back to one (a diamond or a cycle) shares it; its maps are
// made before its mounts are read, so a copy taken meanwhile sees every entry.
func buildScopeIndex(lp *spec.LoadedProject, byID map[int64]defaultsIndex, remote nodeScope) defaultsIndex {
	idx := defaultsIndex{origin: nodeScope{}, candy: nodeScope{}, remote: remote, namespaces: map[string]defaultsIndex{}}
	byID[lp.ID] = idx
	add := func(n *spec.ParsedNode) {
		if n == nil || n.Name == "" {
			return
		}
		scope := idx.origin
		if isCandySource(n) && !requireProjectLoader().CandyIsImage(*n) {
			scope = idx.candy
		}
		if _, ok := scope[n.Name]; !ok {
			scope[n.Name] = n
		}
	}
	for i := range lp.Docs {
		for j := range lp.Docs[i].Project.Nodes {
			add(&lp.Docs[i].Project.Nodes[j])
		}
	}
	for i := range lp.Discovered {
		for j := range lp.Discovered[i].Docs {
			for k := range lp.Discovered[i].Docs[j].Nodes {
				add(&lp.Discovered[i].Docs[j].Nodes[k])
			}
		}
	}
	for _, nm := range lp.Namespaces {
		switch {
		case nm == nil:
		case nm.Ref:
			if shared, ok := byID[nm.RefID]; ok {
				idx.namespaces[nm.Alias] = shared
			}
		default:
			idx.namespaces[nm.Alias] = buildScopeIndex(&nm.Project, byID, remote)
		}
	}
	return idx
}

// scopeOf follows the namespaces a reference names (D-REF-1: a dotted name's first segment is a
// namespace if one with that name exists, otherwise a node of this project) and returns the index
// of the project the reference lands in, with the name it has there.
func (idx defaultsIndex) scopeOf(ref string) (defaultsIndex, string) {
	for {
		head, rest, ok := strings.Cut(ref, ".")
		sub, mounted := idx.namespaces[head]
		if !ok || !mounted {
			return idx, ref
		}
		idx, ref = sub, rest
	}
}

// originNode is the box or deployment an origin edge names, with the index its own references
// resolve in.
func (idx defaultsIndex) originNode(ref string) (*spec.ParsedNode, defaultsIndex) {
	scope, name := idx.scopeOf(ref)
	return compositionNode(name, scope.origin), scope
}

// projectNodeDefaultStep is the project's effective document `default:` as a NODE step: the
// node-form partial (D-DEF-2) without the document-level `image_registry` (D-CANDY-10), which is
// not a field a pod or vm writes. With a local document the root carries the authoritative
// effective value (`linkProjectDefaults` wrote it); without one it is the first document in walk
// order whose `default:` is not null — the value the root-wins document merge keeps.
func projectNodeDefaultStep(lp *spec.LoadedProject, localPresent bool) map[string]any {
	if len(lp.Docs) == 0 {
		return nil
	}
	docs := lp.Docs
	if localPresent {
		docs = docs[:1]
	}
	for i := range docs {
		v, ok, err := directiveValue(docs[i].Directives, defaultKey)
		if err != nil || !ok || v == nil {
			continue
		}
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		delete(m, "image_registry")
		if len(m) == 0 {
			continue
		}
		return m
	}
	return nil
}

// resolveNodeDefaults resolves one parsed node and recurses into its member children.
func resolveNodeDefaults(pn *spec.ParsedNode, idx defaultsIndex, docStep, ancestors any, depth int) error {
	if pn == nil || depth > maxDefaultChainDepth {
		return nil
	}
	body, ok, err := decodeRawObject(pn.Body)
	if err != nil {
		return fmt.Errorf("node %q: %w", pn.Name, err)
	}
	if !ok {
		// A scalar cross-ref body (e.g. `vm: pg-vm`) carries no authored fields to resolve; its
		// origin already supplies them, and member children still resolve below.
		return resolveNodeChildren(pn, idx, docStep, ancestors, depth)
	}
	ownDefault, hasOwnDefault := body[defaultKey]
	own := withoutKey(body, defaultKey)
	origin := nodeOriginName(own, idx, pn.Name)
	venue := isDeployVenue(pn)
	switch {
	case venue && !isLeafOnlyVenue(pn):
		var def any
		if docStep != nil {
			def = mergeDefaultStep(def, docStep)
		}
		if origin != "" {
			steps, err := originDefaultSteps(origin, pn.Disc, idx, 0, map[*spec.ParsedNode]bool{})
			if err != nil {
				return fmt.Errorf("%s: %w", pn.Name, err)
			}
			for _, step := range steps {
				def = mergeDefaultStep(def, step)
			}
		}
		if ancestors != nil {
			def = mergeDefaultStep(def, ancestors)
		}
		resolved := mergeDefaultStep(def, own)
		// The merge shares each step's nested maps, and the entry-default expansion below mutates
		// its map in place — clone first so one node's resolution never rewrites the shared document
		// or origin steps of the next.
		resolved = cloneDefaultValue(resolved)
		if m, ok := resolved.(map[string]any); ok {
			var declared map[string]map[string]bool
			if markedEntryDefaultPresent(m) {
				if declared, err = declaredEntryNames(m, origin, idx); err != nil {
					return fmt.Errorf("%s: %w", pn.Name, err)
				}
			}
			expandEntryDefaults(m, declared)
			resolved = m
		}
		out, err := json.Marshal(resolved)
		if err != nil {
			return fmt.Errorf("node %q: to json: %w", pn.Name, err)
		}
		pn.Body = out
	case isCandySource(pn):
		// A candy/box body has no resolved fields of its own to write (D-DEF-2: a box's own fields
		// are never defaulted); its `default:` is consumed by the deploys that compose it and is
		// stripped after the whole project is resolved (stripCandySourceDefault).
	}
	childAncestors := ancestors
	if venue && hasOwnDefault && ownDefault != nil {
		// A node's own `default:` is the nearest node-level step for the nodes written in it
		// (a cluster's `default:` for its workloads), so it layers over the inherited steps. It is
		// passed down even for a leaf-only venue, which keeps its `default:` in its own body (its
		// schema declares it) but does not receive the node-form chain itself.
		childAncestors = mergeDefaultStep(ancestors, ownDefault)
	}
	return resolveNodeChildren(pn, idx, docStep, childAncestors, depth)
}

func resolveNodeChildren(pn *spec.ParsedNode, idx defaultsIndex, docStep, ancestors any, depth int) error {
	for _, ch := range pn.Children {
		if err := resolveNodeDefaults(ch, idx, docStep, ancestors, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// isDeployVenue reports whether pn is a deployment node (a resource kind or an external deploy
// substrate whose body is a deploy shape) — data-driven from the registry-derived kind sets and
// the loader's own classifier (D-CORE-2: no kind word). A same-kind template (`source:`, no
// cross-ref, no members) is not a deployment.
func isDeployVenue(pn *spec.ParsedNode) bool {
	t := loaderThreaded()
	if !t.DeploySubstrates[pn.Disc] && !spec.ResourceKindSet()[pn.Disc] {
		return false
	}
	return requireProjectLoader().IsDeployShape(*pn)
}

// isLeafOnlyVenue reports whether pn's substrate is a LEAF venue (a cluster): it nests workloads
// but does not itself write the node-form fields, so the chain is not folded into its own body
// (D-DEF-2: a node `default:` is a partial of the fields a pod or vm writes). Its `default:` still
// reaches its workloads as the nearest node-level step.
func isLeafOnlyVenue(pn *spec.ParsedNode) bool {
	traits := loaderThreaded().DeployTraits[pn.Disc]
	return traits != nil && traits.LeafOnly
}

// isCandySource reports whether pn is a candy/box entity, asked of its provider (the same
// data-driven IsCandyKind carrier materializeDiscoveredNode uses) rather than by kind word.
func isCandySource(pn *spec.ParsedNode) bool {
	prov, ok := providerRegistry.ResolveKind(pn.Disc)
	if !ok {
		return false
	}
	ck, ok := prov.(spec.CandyKindCarrier)
	return ok && ck.IsCandyKind()
}

// nodeOriginName returns the node a deploy's `from:` (or `image:`) names inside this project, or
// "" when it names no project node (an OCI image reference, an absent field).
func nodeOriginName(body map[string]any, idx defaultsIndex, self string) string {
	for _, key := range []string{"from", "image"} {
		ref, ok := body[key].(string)
		if !ok || ref == "" {
			continue
		}
		for _, candidate := range []string{ref, strings.SplitN(ref, ":", 2)[0]} {
			if candidate == self {
				continue
			}
			scope, name := idx.scopeOf(candidate)
			if _, ok := scope.origin[name]; ok {
				return candidate
			}
		}
	}
	return ""
}

// originDefaultSteps returns the origin steps of name in least-specific-first order: for a box,
// its base box's chain, then the defaults of the candies it composes (in composition order, so a
// later candy is nearer), then its own `default:` (DESIGN §14.5: the box's own default is more
// specific than its candies). A deployment origin that makes the node an instance (D-DEP-9: a
// `pod` or `vm` naming a `pod` or `vm`, a `kubernetes` naming a `kubernetes`) contributes the
// source's own origin chain and then its body; any other non-box origin contributes no step.
// instanceKind is the kind of the node being resolved, and is empty when the origin is reached
// through a box's base chain.
func originDefaultSteps(name, instanceKind string, idx defaultsIndex, depth int, seen map[*spec.ParsedNode]bool) ([]any, error) {
	if depth > maxDefaultChainDepth {
		return nil, nil
	}
	scope, local := idx.scopeOf(name)
	node, ok := scope.origin[local]
	if !ok || seen[node] {
		return nil, nil
	}
	body, ok, err := decodeRawObject(node.Body)
	if err != nil || !ok {
		return nil, nil
	}
	seen[node] = true
	if !isCandySource(node) {
		// A deployment origin makes the deployment that names it an INSTANCE only where D-DEP-9
		// says so: a `pod` or `vm` naming a `pod` or `vm`, a `kubernetes` naming a `kubernetes`.
		// Every other non-box origin — a volume cloned from a volume (D-VOL-7), a capture box
		// reaching its captured deployment through the box chain (instanceKind is empty there) —
		// contributes no step.
		if !isInstanceOf(instanceKind, node.Disc) {
			return nil, nil
		}
		return deploymentOriginSteps(node, body, scope, depth, seen)
	}
	var steps []any
	// The candies the box composes are the LEAST specific step of its origin (DESIGN §14.5 ranks
	// the `from:` origin — the box's `default:`, walked through its base chain — above them).
	for _, listKey := range []string{"candy", "require"} {
		for _, ref := range stringList(body[listKey]) {
			cs, err := candyDefaultSteps(ref, scope, depth+1, seen)
			if err != nil {
				return nil, err
			}
			steps = append(steps, cs...)
		}
	}
	// The base chain is part of the origin, so it outranks the composed candies; its own steps
	// come back least-specific-first.
	if base, ok := body["from"].(string); ok && base != "" {
		for _, candidate := range []string{base, strings.SplitN(base, ":", 2)[0]} {
			bs, err := originDefaultSteps(candidate, "", scope, depth+1, seen)
			if err != nil {
				return nil, err
			}
			steps = append(steps, bs...)
		}
	}
	// The box's own `default:` is the most specific step of its origin.
	if d, ok := body[defaultKey]; ok && d != nil {
		steps = append(steps, d)
	}
	return steps, nil
}

// isInstanceOf reports whether a deployment of kind child naming a deployment of kind source is an
// instance of it (D-DEP-9): a `pod` or `vm` of a `pod` or `vm`, a `kubernetes` of a `kubernetes`.
func isInstanceOf(child, source string) bool {
	machine := func(kind string) bool { return kind == "pod" || kind == "vm" }
	return (machine(child) && machine(source)) || (child == "kubernetes" && source == "kubernetes")
}

// deploymentOriginSteps returns the origin steps of a source deployment an instance names: the
// steps of the source's own origin (a box, a source, or another deployment), least-specific
// first, then the source's body with the keys that name or default its origin removed.
func deploymentOriginSteps(node *spec.ParsedNode, body map[string]any, idx defaultsIndex, depth int, seen map[*spec.ParsedNode]bool) ([]any, error) {
	var steps []any
	if origin := nodeOriginName(body, idx, node.Name); origin != "" {
		originSteps, err := originDefaultSteps(origin, node.Disc, idx, depth+1, seen)
		if err != nil {
			return nil, err
		}
		steps = append(steps, originSteps...)
	}
	own := withoutKey(withoutKey(withoutKey(body, defaultKey), "from"), "image")
	if len(own) > 0 {
		steps = append(steps, withoutIdentityBound(own))
	}
	return steps, nil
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

// candyDefaultSteps returns one layer candy's chain: the candies it composes (less specific), then
// its own `default:`. A candy composed by a remote reference is read from its repository.
func candyDefaultSteps(ref string, idx defaultsIndex, depth int, seen map[*spec.ParsedNode]bool) ([]any, error) {
	if depth > maxDefaultChainDepth {
		return nil, nil
	}
	node, scope, err := idx.composedCandy(ref)
	if err != nil || node == nil || seen[node] {
		return nil, err
	}
	body, ok, err := decodeRawObject(node.Body)
	if err != nil || !ok {
		return nil, nil
	}
	seen[node] = true
	var steps []any
	for _, listKey := range []string{"candy", "require"} {
		for _, r := range stringList(body[listKey]) {
			cs, err := candyDefaultSteps(r, scope, depth+1, seen)
			if err != nil {
				return nil, err
			}
			steps = append(steps, cs...)
		}
	}
	if d, ok := body[defaultKey]; ok && d != nil {
		steps = append(steps, d)
	}
	return steps, nil
}

// composedCandy is the node a composition edge names, with the index its own references resolve
// in, or nil when the project holds no such candy: a remote reference is fetched (remoteCandy),
// and any other reference is looked up among the candies of the scope it names.
func (idx defaultsIndex) composedCandy(ref string) (*spec.ParsedNode, defaultsIndex, error) {
	if spec.IsRemoteCandyRefString(ref) {
		node, err := idx.remoteCandy(ref)
		return node, idx, err
	}
	scope, name := idx.scopeOf(ref)
	return compositionNode(name, scope.candy), scope, nil
}

// fetchRemoteRepo is the local directory of a remote repository at a version: the fetch the scan
// and the plugin prescan make (CHARLY_REPO_OVERRIDE, the cache, a mutable ref's refresh). It is a
// package var so a unit test resolves a reference to a fixture directory without a network.
var fetchRemoteRepo = coreEnsureRepoDownloaded

// remoteCandy fetches the candy a remote reference names and keeps it in the index under the bare
// reference, so two remote candies whose references end in the same segment stay distinct. The
// reference is read by the scan itself (ScanRemoteCandy), which names the candy it is — or, for the
// root of a project repository, every candy that repository provides — and qualifies a candy's
// plain sibling names to its own repository. The candy's `default:` and declarations are its
// manifest's body as written.
func (idx defaultsIndex) remoteCandy(ref string) (*spec.ParsedNode, error) {
	key := spec.BareCandyRef(ref)
	if node, ok := idx.remote[key]; ok {
		return node, nil
	}
	p := spec.ParseRemoteRef(ref)
	dir, err := fetchRemoteRepo(p.RepoPath, p.Version)
	if err != nil {
		return nil, fmt.Errorf("candy %s: fetch: %w", ref, err)
	}
	scanned, err := requireCandyScanner().ScanRemoteCandy(dir, p.RepoPath, map[string]bool{key: true}, parseCandyYAML)
	if err != nil {
		return nil, fmt.Errorf("candy %s: %w", ref, err)
	}
	var body map[string]any
	if sc, ok := scanned[key]; ok {
		if body, err = remoteManifestCandyBody(filepath.Join(dir, p.SubPath, spec.UnifiedFileName)); err != nil {
			return nil, fmt.Errorf("candy %s: %w", ref, err)
		}
		body["candy"] = composedRefs(sc.Refs.IncludedCandy, p.Version)
		body["require"] = composedRefs(sc.Refs.Require, p.Version)
	} else {
		names := make([]string, 0, len(scanned))
		for name := range scanned {
			names = append(names, name)
		}
		sort.Strings(names)
		entries := make([]spec.CandyRefEntry, 0, len(names))
		for _, name := range names {
			entries = append(entries, spec.CandyRefEntry{Resolved: name})
		}
		body = map[string]any{"candy": composedRefs(entries, p.Version)}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("candy %s: %w", ref, err)
	}
	node := &spec.ParsedNode{Name: p.Name, Body: raw}
	idx.remote[key] = node
	return node, nil
}

// composedRefs writes a scanned candy's references as composition edges: a remote reference as
// authored, a sibling the scan qualified at the composing reference's version, and any other name
// as authored, a candy of the project.
func composedRefs(entries []spec.CandyRefEntry, version string) []any {
	refs := make([]any, 0, len(entries))
	for _, e := range entries {
		switch {
		case e.Resolved == "":
			refs = append(refs, e.Raw)
		case version == "":
			refs = append(refs, "@"+e.Resolved)
		default:
			refs = append(refs, "@"+e.Resolved+":"+version)
		}
	}
	return refs
}

// remoteManifestCandyBody is the authored body of the candy a manifest declares: the one
// candy-manifest parser chooses the node (its first candy node), and the node's body is read as
// written, so a `default:` reaches the chain with exactly the fields its author set.
func remoteManifestCandyBody(path string) (map[string]any, error) {
	ly, _, err := parseCandyYAML(path)
	if err != nil {
		return nil, err
	}
	if ly.Name == "" {
		return map[string]any{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	body, ok := doc[ly.Name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: no candy body under %q", path, ly.Name)
	}
	return body, nil
}

// candyRefName is a candy reference's local name: a plain name as written, and for a pinned
// `@github`/`@oci` reference the last path segment with its version suffix removed.
func candyRefName(ref string) string {
	s := ref
	if i := strings.LastIndex(s, ":"); i > strings.LastIndex(s, "/") {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// stringList flattens a raw JSON value that is a list of strings.
func stringList(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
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

// markedEntryDefaultPresent reports whether the resolved body carries an entry default on a
// map the schema marks (D-DEF-6). When none does, the expansion has nothing to add and the
// composition walk is skipped.
func markedEntryDefaultPresent(body map[string]any) bool {
	for field := range spec.FieldCovers {
		entries, ok := body[field].(map[string]any)
		if !ok {
			continue
		}
		if _, ok := entries[defaultKey]; ok {
			return true
		}
	}
	return false
}

// declaredEntryNames returns the declarations each marked named-entry map covers for this
// node (D-DEF-6). spec.FieldCovers is the schema's cover table, so core names no kind,
// verb or capability word (D-CORE-2): the capability-set field, the declaration name and
// the declaration kind all come from the table.
func declaredEntryNames(body map[string]any, origin string, idx defaultsIndex) (map[string]map[string]bool, error) {
	if len(spec.FieldCovers) == 0 {
		return nil, nil
	}
	out := make(map[string]map[string]bool, len(spec.FieldCovers))
	for field, cover := range spec.FieldCovers {
		names := map[string]bool{}
		switch cover.Kind {
		case spec.CoverProvide:
			// The effective provides of the capability type visible to the node: its own
			// provide surface and every provide on the composed stack.
			collectProvideNames(body, cover, names)
			if err := walkComposition(origin, idx, func(b map[string]any) { collectProvideNames(b, cover, names) }); err != nil {
				return nil, err
			}
		case spec.CoverDeclare:
			// The entries the composed candies declare under the named map.
			if err := walkComposition(origin, idx, func(b map[string]any) { collectDeclaredNames(b, cover.Name, names) }); err != nil {
				return nil, err
			}
		default:
			continue
		}
		if len(names) > 0 {
			out[field] = names
		}
	}
	return out, nil
}

// collectProvideNames adds the names one node provides for one capability type. The
// cover's Kind is the capability-set field (the `@covers(provide=…)` surface) and its
// Name is the capability type's row.
func collectProvideNames(body map[string]any, cover spec.FieldCover, names map[string]bool) {
	provides, ok := body[cover.Kind].(map[string]any)
	if !ok {
		return
	}
	entries, ok := provides[cover.Name].(map[string]any)
	if !ok {
		return
	}
	addDeclaredNames(entries, names)
}

// collectDeclaredNames adds the entries one node declares under the map the cover names.
func collectDeclaredNames(body map[string]any, mapField string, names map[string]bool) {
	entries, ok := body[mapField].(map[string]any)
	if !ok {
		return
	}
	addDeclaredNames(entries, names)
}

func addDeclaredNames(entries map[string]any, names map[string]bool) {
	for name := range entries {
		if name != defaultKey {
			names[name] = true
		}
	}
}

// walkComposition visits every node reachable from a deploy's composition edges — its
// `from:`/`image:` origin and the candies a box composes (`candy:`, `require:`) — so a
// cover marking sees the whole composed stack (DESIGN §14.5: the box and its candies). Each edge
// resolves in its own scope (defaultsIndex). A reference that names no project node (an OCI
// image ref) contributes nothing.
func walkComposition(ref string, idx defaultsIndex, visit func(map[string]any)) error {
	node, scope := idx.originNode(ref)
	return walkCompositionNode(node, scope, visit, map[*spec.ParsedNode]bool{}, 0)
}

func walkCompositionNode(node *spec.ParsedNode, idx defaultsIndex, visit func(map[string]any), seen map[*spec.ParsedNode]bool, depth int) error {
	if node == nil || seen[node] || depth > maxDefaultChainDepth {
		return nil
	}
	seen[node] = true
	body, ok, err := decodeRawObject(node.Body)
	if err != nil || !ok {
		return nil
	}
	visit(body)
	for _, key := range []string{"from", "image"} {
		if next, ok := body[key].(string); ok {
			base, scope := idx.originNode(next)
			if err := walkCompositionNode(base, scope, visit, seen, depth+1); err != nil {
				return err
			}
		}
	}
	for _, listKey := range []string{"candy", "require"} {
		for _, next := range stringList(body[listKey]) {
			child, scope, err := idx.composedCandy(next)
			if err != nil {
				return err
			}
			if err := walkCompositionNode(child, scope, visit, seen, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// compositionNode resolves a composition reference to the node it names in scope, using the
// same candidates the defaults chain uses: the ref as written, its colon-free prefix (a VM
// NAME:TAG origin) and the local name of a pinned `@github`/`@oci` candy ref.
func compositionNode(ref string, scope nodeScope) *spec.ParsedNode {
	for _, candidate := range []string{ref, strings.SplitN(ref, ":", 2)[0], candyRefName(ref)} {
		if node, ok := scope[candidate]; ok && candidate != "" {
			return node
		}
	}
	return nil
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

// stripNodeDefault removes a consumed `default:` from a node body so the closed per-kind value
// gate never sees the linker's input.
func stripNodeDefault(pn *spec.ParsedNode) error {
	body, ok, err := decodeRawObject(pn.Body)
	if err != nil || !ok {
		return err
	}
	if _, present := body[defaultKey]; !present {
		return nil
	}
	out, err := json.Marshal(withoutKey(body, defaultKey))
	if err != nil {
		return fmt.Errorf("node %q: to json: %w", pn.Name, err)
	}
	pn.Body = out
	return nil
}

func decodeRawObject(raw json.RawMessage) (map[string]any, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, false, fmt.Errorf("decode body: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		// A scalar cross-ref body (e.g. `vm: pg-vm`) is not a mapping to resolve.
		return nil, false, nil
	}
	return m, true, nil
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

// checkReservedDefaultEntity refuses a document that declares a top-level ENTITY named `default`:
// `default` is the document's document-default directive (D-DEF-2), so the entity would be read
// as the directive and fail later with a confusing shape error. The value is recognised as an
// entity when it carries a recognized kind word at its top level; a genuine document `default:`
// (#NodeDefault: publish/mount/placement/need/use/update_gate/concurrency) never does.
func checkReservedDefaultEntity(label string, raw []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return nil // the CUE gate reports the parse failure precisely
		}
		v, ok := doc[defaultKey]
		if !ok {
			continue
		}
		body, ok := v.(map[string]any)
		if !ok {
			continue
		}
		for key := range body {
			if recognizedKindWord(key) {
				return fmt.Errorf("%s: the top-level name %q is reserved for the document's %s: directive (D-DEF-2); rename the entity", label, defaultKey, defaultKey)
			}
		}
	}
}

// recognizedKindWord reports whether word is a kind or deploy-substrate word this process
// recognizes — registry-derived DATA, never a compiled-in kind name (D-CORE-2).
func recognizedKindWord(word string) bool {
	t := loaderThreaded()
	return t.Kinds[word] || t.DeploySubstrates[word] || t.StructuralKinds[word] || spec.ResourceKindSet()[word]
}
