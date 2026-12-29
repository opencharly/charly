package main

import (
	"slices"

	"cuelang.org/go/cue"
	"go.yaml.in/yaml/v4"
)

// capabilityFields are the fields whose value is a map of capability types, each a map of names (D-CAP-1).
var capabilityFields = []string{"need", "use", "provide"}

// lentEntry is an entry under a capability field of a node that another project writes than the node itself, or the
// host. The words of its type and its shape are those of the plugin that this project declares, which may be of another
// version, or none that the node's own project knows (D-REF-6).
type lentEntry struct {
	path  []string // the field, the type and the name, or the first two for a type without a name
	key   *yaml.Node
	value *yaml.Node
	table kindTable
	forms []cue.Value // those of the body of such a node
	file  string
}

// shapes are the shapes of the entry's value.
func (e lentEntry) shapes() []cue.Value {
	forms := e.forms
	for _, at := range e.path {
		forms = alternatives(fieldsOf(forms, at))
	}
	return forms
}

// body is a body that holds the entry and nothing else.
func (e lentEntry) body() *yaml.Node {
	at := mapping(e.key, e.value)
	for _, step := range slices.Backward(e.path[:len(e.path)-1]) {
		at = mapping(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: step, Line: e.key.Line}, at)
	}
	return at
}

// tableOf are the words of the project that writer stands in, or of the host where no node writes something (D-PLUG-5).
func (l *projectLink) tableOf(writer *linkedNode) kindTable {
	if writer == nil {
		return l.local.kinds
	}
	return writer.Project.kinds
}

// bodyForms are the forms that a table has for the body of n. One that does not know the kind of n has only what a
// `default:` may hold.
func (t kindTable) bodyForms(n *linkedNode) []cue.Value {
	if forms := t.Kinds[n.Kind].forms; forms != nil {
		return forms
	}
	return shapesOf(fieldsOf([]cue.Value{t.document}, "default"))
}

// entryFields is what the schema of the project that writes key says of it. It stands under a capability field of n, at path.
func (l *projectLink) entryFields(n *linkedNode, path []string, key *yaml.Node) []cue.Value {
	writer, _ := l.writerOf(n, key)
	forms := l.tableOf(writer).bodyForms(n)
	for _, at := range path {
		forms = shapesOf(fieldsOf(forms, at))
	}
	return fieldsOf(forms, key.Value)
}

// holdsWords says whether the keys at a place of a body are capability types or the names of one.
func holdsWords(path []string) bool {
	return (len(path) == 1 || len(path) == 2) && slices.Contains(capabilityFields, path[0])
}

// loadNames is a step of the body of a node in which each node named under a capability field has its name in the load.
// Several projects write the steps, and one short name can mean another node in each of them (D-REF-6). No other key names a
// node.
func (l *projectLink) loadNames(step *yaml.Node) *yaml.Node {
	return eachValue(step, func(_, types *yaml.Node) *yaml.Node {
		return eachValue(types, func(_, names *yaml.Node) *yaml.Node {
			if names.Kind != yaml.MappingNode {
				return names
			}
			out := &yaml.Node{Kind: yaml.MappingNode, Line: names.Line}
			for key, value := range entries(names) {
				if to := l.targets[key]; to != nil {
					written := key
					key = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: string(l.ref(to)), Line: key.Line}
					l.targets[key], l.renamed[key] = to, written
				}
				out.Content = append(out.Content, key, value)
			}
			return out
		})
	})
}

// eachValue is a mapping with each value replaced by what of gives for it. Any other value stays as it is.
func eachValue(n *yaml.Node, of func(key, value *yaml.Node) *yaml.Node) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return n
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Line: n.Line}
	for key, value := range entries(n) {
		out.Content = append(out.Content, key, of(key, value))
	}
	return out
}

// mergeEntries is mergeValue for what stands under a capability field: a map per type and per name, whichever project
// knows the word. The entry defaults of a type all stay, the more specific first, for eachEntry to apply.
func (l *projectLink) mergeEntries(n *linkedNode, path []string, more, less *yaml.Node, ended map[*yaml.Node]bool) *yaml.Node {
	if more.Kind != yaml.MappingNode || less.Kind != yaml.MappingNode || ended[more] {
		return mergeValue(more, less, nil, ended)
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Line: more.Line, Content: slices.Clone(more.Content)}
	for key, value := range entries(less) {
		at := 0
		for at < len(more.Content) && !l.sameName(more.Content[at], key) {
			at += 2
		}
		switch {
		case at == len(more.Content) || key.Value == "default":
			out.Content = append(out.Content, key, value)
		case len(path) == 1:
			out.Content[at+1] = l.mergeEntries(n, append(slices.Clone(path), key.Value), more.Content[at+1], value, ended)
		default:
			out.Content[at+1] = l.mergeInto(n, path, more.Content[at], key, more.Content[at+1], value, ended)
		}
	}
	return out
}

// sameName says whether two keys name one thing. A name that the local document writes can name no node of a project
// (D-REF-2), so it is never that of one.
func (l *projectLink) sameName(a, b *yaml.Node) bool {
	return a.Value == b.Value && l.targets[a] == l.targets[b]
}

// mergeInto is mergeValue for an entry under a capability field at path, which moreKey names, and what lessKey gives it.
// Where they are of two versions of a schema, it takes only the fields that the entry can have, as a kind does of a
// `default:`, and n.given remembers them for fitting.
func (l *projectLink) mergeInto(n *linkedNode, path []string, moreKey, lessKey, more, less *yaml.Node, ended map[*yaml.Node]bool) *yaml.Node {
	forms := shapesOf(l.entryFields(n, path, moreKey))
	writer, _ := l.writerOf(n, moreKey)
	other, _ := l.writerOf(n, lessKey)
	if l.tableOf(writer).digest != l.tableOf(other).digest {
		given := n.given[moreKey]
		if given == nil {
			given = map[*yaml.Node]bool{}
			n.given[moreKey] = given
		}
		less = known(less, forms, given)
	}
	return mergeValue(more, less, forms, ended)
}

// known is n without the fields that none of forms has, at every depth. An open value has any. Its keys, and the elements
// of its lists, go into given.
func known(n *yaml.Node, forms []cue.Value, given map[*yaml.Node]bool) *yaml.Node {
	n = resolved(n)
	out := *n
	switch n.Kind {
	case yaml.MappingNode:
		out.Content = nil
		for key, value := range entries(n) {
			fields := fieldsOf(forms, key.Value)
			open := slices.ContainsFunc(forms, func(f cue.Value) bool {
				return f.Allows(cue.Str(key.Value))
			})
			if given[key] = true; len(fields) > 0 {
				all := value
				if value = known(all, shapesOf(fields), given); emptied(all, value) {
					continue
				}
			} else if !open {
				continue
			}
			out.Content = append(out.Content, key, value)
		}
	case yaml.SequenceNode:
		if elements := shapesOf(elementsOf(forms)); len(elements) > 0 {
			out.Content = nil
			for _, element := range n.Content {
				element = known(element, elements, given)
				given[element] = true
				out.Content = append(out.Content, element)
			}
		}
	}
	return &out
}

// fitted is a body, its defaults applied, whose entries under a capability field have no value from a step of another
// version that the schema of their own writer refuses.
func (l *projectLink) fitted(n *linkedNode, body *yaml.Node) *yaml.Node {
	return eachValue(body, func(under, types *yaml.Node) *yaml.Node {
		return eachValue(types, func(word, names *yaml.Node) *yaml.Node {
			return eachValue(names, func(name, entry *yaml.Node) *yaml.Node {
				given := n.given[name]
				if given == nil {
					return entry
				}
				writer, _ := l.writerOf(n, name)
				forms := shapesOf(l.entryFields(n, []string{under.Value, word.Value}, name))
				return l.tableOf(writer).fit(entry, forms, given)
			})
		})
	})
}

// fit is n with each part of given that the value can have. Where the parts together are refused, it is what n has without
// them.
func (t kindTable) fit(n *yaml.Node, forms []cue.Value, given map[*yaml.Node]bool) *yaml.Node {
	refused := func(n *yaml.Node, forms []cue.Value) bool {
		return (&schemaJudge{ctx: t.ctx}).refused(n, forms) != nil
	}
	out := *n
	switch n.Kind {
	case yaml.MappingNode:
		out.Content = nil
		for key, value := range entries(n) {
			fields := shapesOf(fieldsOf(forms, key.Value))
			fits := t.fit(value, fields, given)
			if !given[key] || !refused(fits, fields) && !emptied(value, fits) {
				out.Content = append(out.Content, key, fits)
			}
		}
	case yaml.SequenceNode:
		out.Content = nil
		elements := shapesOf(elementsOf(forms))
		for _, element := range n.Content {
			if fits := t.fit(element, elements, given); !given[element] || !refused(fits, elements) {
				out.Content = append(out.Content, fits)
			}
		}
	}
	if refused(&out, forms) {
		return lessGiven(n, given)
	}
	return &out
}

// emptied says whether nothing is left of what a value held.
func emptied(all, left *yaml.Node) bool {
	return len(left.Content) == 0 && len(resolved(all).Content) > 0
}

// lessGiven is a value without the parts of given.
func lessGiven(n *yaml.Node, given map[*yaml.Node]bool) *yaml.Node {
	out := *n
	switch n.Kind {
	case yaml.MappingNode:
		out.Content = nil
		for key, value := range entries(n) {
			if !given[key] {
				out.Content = append(out.Content, key, lessGiven(value, given))
			}
		}
	case yaml.SequenceNode:
		out.Content = nil
		for _, element := range n.Content {
			if !given[element] {
				out.Content = append(out.Content, lessGiven(element, given))
			}
		}
	}
	return &out
}

// lentTo parts the body of n, its defaults applied, into what the schema of its own project judges and the entries that
// the schema of another does.
func (l *projectLink) lentTo(n *linkedNode, body *yaml.Node) (own *yaml.Node, lent []lentEntry) {
	gone := map[*yaml.Node]bool{}
	add := func(key, value *yaml.Node, path ...string) {
		writer, file := l.writerOf(n, key)
		if writer != nil && writer.Project == n.Project {
			return
		}
		table := l.tableOf(writer)
		gone[key] = true
		lent = append(lent, lentEntry{path: path, key: key, value: value, table: table, forms: table.bodyForms(n), file: file})
	}
	for _, under := range capabilityFields {
		types := field(body, under)
		if types == nil {
			continue
		}
		for word, names := range entries(types) {
			if len(names.Content) == 0 {
				add(word, names, under, word.Value)
			}
			for name, value := range entries(names) {
				add(name, value, under, word.Value, name.Value)
			}
		}
	}
	if len(gone) == 0 {
		return body, nil // one tree: nothing is judged by another schema
	}
	return lessKeys(body, gone), lent
}

// lessKeys is a mapping without the keys that are gone, at any depth, and without what this leaves empty.
func lessKeys(n *yaml.Node, gone map[*yaml.Node]bool) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Line: n.Line}
	for key, value := range entries(n) {
		if gone[key] {
			continue
		}
		if value.Kind == yaml.MappingNode && len(value.Content) > 0 {
			if value = lessKeys(value, gone); len(value.Content) == 0 {
				continue
			}
		}
		out.Content = append(out.Content, key, value)
	}
	return out
}

// walk goes through the body of n, its defaults applied, each part of it by the schema that knows it.
func (n *linkedNode) walk(w schemaWalk) {
	w.table = n.Project.kinds
	w.mapping(n.own, n.forms)
	for _, e := range n.lent {
		w.table = e.table
		w.mapping(e.body(), e.forms)
	}
}

// put writes a value at a path of a body, and makes the maps on the way.
func put(body map[string]any, path []string, value any) {
	for _, at := range path[:len(path)-1] {
		next, _ := body[at].(map[string]any)
		if next == nil {
			next = map[string]any{}
		}
		body[at], body = next, next
	}
	body[path[len(path)-1]] = value
}
