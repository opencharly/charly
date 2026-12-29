package main

import (
	"maps"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// withDefaults is the body of a node with every default applied, once, before any plugin sees the node
// (DESIGN's heading "Defaults", D-DEF-3). It reads what a field is from the composed schema and names no kind,
// verb or capability word. Each value keeps the document node it was written as, so its line and the
// scope of a reference in it stay known.
func (l *projectLink) withDefaults(n *linkedNode) *yaml.Node {
	forms := n.forms
	// What the author wrote stays whole. A default that would make a second form of it is left out.
	out := without(n.Body, func(key string) bool { return len(fieldsOf(forms, key)) == 0 })
	ended := map[*yaml.Node]bool{}
	n.given = map[*yaml.Node]map[*yaml.Node]bool{}
	out = l.loadNames(out)
	// anyOf is under which of `need:` and `use:` the most specific step writes a type without a name.
	anyOf := map[string]string{}
	oneAny(anyOf, out)
	for _, step := range append(l.defaultSteps(n), schemaDefault(forms)) {
		step = oneAny(anyOf, l.loadNames(step))
		for key, value := range entries(l.sameStrength(n, out, step)) {
			if own := field(out, key.Value); own != nil && slices.Contains(capabilityFields, key.Value) {
				merged := l.mergeEntries(n, []string{key.Value}, own, value, ended)
				out = without(out, func(at string) bool { return at == key.Value })
				out.Content = append(out.Content, key, merged)
			} else {
				out = mergeValue(out, mapping(key, value), forms, ended)
			}
		}
	}
	out = l.fitted(n, l.expand(n, out, forms))
	n.own, n.lent = l.lentTo(n, out)
	return out
}

// defaultSteps are the steps of the chain below the node's own body, most specific first. A command's flags
// come before them, and the schema's own default after.
func (l *projectLink) defaultSteps(n *linkedNode) []*yaml.Node {
	var steps []*yaml.Node
	add := func(step *yaml.Node) {
		if step != nil && step.Kind == yaml.MappingNode {
			steps = append(steps, step)
		}
	}
	// A `default: null` ends every `default:` less specific than it (D-DEF-5).
	ended := false
	addDefault := func(step *yaml.Node) {
		if !ended && step != nil {
			add(step)
			ended = step.Tag == "!!null"
		}
	}
	for i, layer := range n.layers() {
		if layer.node != nil && layer.node != n {
			add(shared(layer.node.Body))
		}
		if !n.deployment() {
			continue
		}
		for _, step := range layer.defaults {
			if i > 0 {
				step = shared(step)
			}
			addDefault(step)
		}
	}
	if !n.deployment() {
		return steps
	}
	// What a box or a candy writes is a step too (D-DEF-7), that of one that comes later in the stack first.
	for _, candy := range slices.Backward(l.stacks[n]) {
		for _, m := range candy.made() {
			add(capabilitiesWritten(m.Body))
			addDefault(field(m.Body, "default"))
		}
	}
	for _, step := range l.documentDefaults(n.home()) {
		addDefault(step)
	}
	return steps
}

// capabilitiesWritten is what a body writes under `need:`, `use:` and `provide:`.
func capabilitiesWritten(body *yaml.Node) *yaml.Node {
	return without(body, func(key string) bool { return !slices.Contains(capabilityFields, key) })
}

// oneAny is a step without each type that it writes without a name under the other of `need:` and `use:` than what
// is more specific writes it under, and records what it writes first: any entry of a type is one capability (D-CAP-6).
func oneAny(anyOf map[string]string, step *yaml.Node) *yaml.Node {
	for _, under := range []string{"need", "use"} {
		types := field(step, under)
		if types == nil {
			continue
		}
		for word, names := range entries(resolved(types)) {
			if !withoutName(names) {
				continue
			}
			switch first, written := anyOf[word.Value]; {
			case !written:
				anyOf[word.Value] = under
			case first != under:
				step = with(step, under, without(field(step, under), func(key string) bool { return key == word.Value }))
			}
		}
	}
	return step
}

// withoutName says whether the entries of a type are written without a name, as `gpu: {}` is.
func withoutName(names *yaml.Node) bool {
	names = resolved(names)
	return names.Kind == yaml.MappingNode && len(names.Content) == 0
}

// sameStrength is a step with each entry under `need:` or `use:` moved to the one of the two under which what is more
// specific, out, has it, and with the fields that form has: one entry is one of the two (D-CAP-6).
func (l *projectLink) sameStrength(n *linkedNode, out, step *yaml.Node) *yaml.Node {
	for _, move := range [][2]string{{"use", "need"}, {"need", "use"}} {
		from, to := field(step, move[0]), field(step, move[1])
		if from == nil || field(out, move[1]) == nil {
			continue
		}
		for word, names := range entries(resolved(from)) {
			there := field(field(out, move[1]), word.Value)
			for name, entry := range entries(names) {
				if name.Value == "default" || !l.hasName(there, name) {
					continue
				}
				forms := shapesOf(l.entryFields(n, []string{move[1], word.Value}, name))
				to = added(to, word, name, known(entry, forms, map[*yaml.Node]bool{}))
				from = take(from, word, name)
				step = with(with(step, move[0], from), move[1], to)
			}
		}
	}
	return step
}

// hasName says whether a map of named entries writes a name.
func (l *projectLink) hasName(names, sought *yaml.Node) bool {
	if names == nil {
		return false
	}
	for name := range entries(names) {
		if l.sameName(name, sought) {
			return true
		}
	}
	return false
}

// added is types, a capability field, with an entry more under a type.
func added(types, word, name, entry *yaml.Node) *yaml.Node {
	names := &yaml.Node{Kind: yaml.MappingNode, Line: word.Line}
	if at := field(types, word.Value); at != nil && at.Kind == yaml.MappingNode {
		names.Content = slices.Clone(at.Content)
	}
	names.Content = append(names.Content, name, entry)
	return with(types, word.Value, names)
}

// take is types without one entry of a type.
func take(types, word, name *yaml.Node) *yaml.Node {
	at := field(types, word.Value)
	return with(types, word.Value, without(at, func(key string) bool { return key == name.Value }))
}

// with is a mapping, which may be nil, with a value at a key. The key's own node stays where the mapping had it.
func with(n *yaml.Node, key string, value *yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode}
	if n != nil && n.Kind == yaml.MappingNode {
		out.Line, out.Content = n.Line, slices.Clone(n.Content)
	}
	for at := 0; at < len(out.Content); at += 2 {
		if out.Content[at].Value == key {
			out.Content[at+1] = value
			return out
		}
	}
	out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
	return out
}

// instanceLayer is what one written deployment gives a node of its instance: the node of that name it writes, if it
// does, and each `default:` around that place, nearest first.
type instanceLayer struct {
	node     *linkedNode
	defaults []*yaml.Node
}

// layers are what a node takes its fields from, the more specific first: the document it stands in, then each source
// (D-DEP-9). A source comes with all it writes, so its nodes come after a `default:` of the instance, and before its own.
func (n *linkedNode) layers() []instanceLayer {
	var out []instanceLayer
	if n.Parent == nil {
		out = append(out, instanceLayer{node: n})
	} else {
		for _, layer := range n.Parent.layers() {
			in := instanceLayer{defaults: layer.defaults}
			if layer.node != nil {
				if same := layer.node.Placed[n.Name]; same != nil && !same.Taken {
					in.node = same
				}
				if step := field(layer.node.Body, "default"); step != nil && !n.IsBeside {
					in.defaults = append([]*yaml.Node{step}, layer.defaults...)
				}
			}
			out = append(out, in)
		}
	}
	for _, source := range n.Source {
		out = append(out, instanceLayer{node: source})
	}
	return out
}

// documentDefaults are the `default:` of the local document and that of a project, most specific first.
func (l *projectLink) documentDefaults(p *project) []*yaml.Node {
	steps := []*yaml.Node{l.local.body}
	for _, doc := range p.Docs {
		if at := doc.Directives["default"]; at != nil {
			steps = append(steps, resolved(at))
		}
	}
	return steps
}

// registryOf is where a project publishes its boxes: the effective `image_registry` of its document, empty
// when there is none (D-CANDY-10).
func (l *projectLink) registryOf(p *project) spec.ImageRegistry {
	for _, step := range l.documentDefaults(p) {
		if at := field(step, "image_registry"); at != nil {
			return spec.ImageRegistry(at.Value)
		}
	}
	return ""
}

// shared is what an instance takes from the body of its source: all but the values bound to the source's
// own identity, a pinned published port and the place of an implicit volume (D-DEP-9).
func shared(body *yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Line: body.Line}
	for key, value := range entries(body) {
		value = resolved(value)
		if (key.Value == "publish" || key.Value == "mount") && value.Kind == yaml.MappingNode {
			kept := &yaml.Node{Kind: yaml.MappingNode, Line: value.Line}
			for name, entry := range entries(value) {
				entry = resolved(entry)
				port, volume := field(entry, "port"), field(entry, "name")
				entry = without(entry, func(at string) bool {
					return at == "port" && port.Tag == "!!int" || at == "host" && volume == nil
				})
				kept.Content = append(kept.Content, name, entry)
			}
			value = kept
		}
		out.Content = append(out.Content, key, value)
	}
	return out
}

// without is a mapping less the keys drop names.
func without(n *yaml.Node, drop func(key string) bool) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return n
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Line: n.Line}
	for key, value := range entries(n) {
		if !drop(key.Value) {
			out.Content = append(out.Content, key, value)
		}
	}
	return out
}

// mergeValue gives more, which is the more specific, what less has and more does not: a map per key, a list of
// named entries per name, any other value not at all. A null in more stays, because it clears (D-DEF-5). A null in
// less ends the value: no step after it gives the value anything. ended holds the values that have ended.
func mergeValue(more, less *yaml.Node, forms []cue.Value, ended map[*yaml.Node]bool) *yaml.Node {
	more, less = resolved(more), resolved(less)
	switch {
	// A scalar takes nothing from another value, and a reference is known by the node it is written with.
	case more.Kind == yaml.ScalarNode, ended[more]:
		return more
	case less.Tag == "!!null":
		// A copy, because the document's own node is part of other values too.
		own := *more
		ended[&own] = true
		return &own
	case more.Kind == yaml.MappingNode && less.Kind == yaml.MappingNode:
		out := &yaml.Node{Kind: yaml.MappingNode, Line: more.Line, Content: slices.Clone(more.Content)}
		for key, value := range entries(less) {
			at := 0
			for at < len(more.Content) && more.Content[at].Value != key.Value {
				at += 2
			}
			if at == len(more.Content) {
				out.Content = append(out.Content, key, value)
				continue
			}
			out.Content[at+1] = mergeValue(more.Content[at+1], value, shapesOf(fieldsOf(forms, key.Value)), ended)
		}
		if !oneForm(forms, out) {
			return more
		}
		return out
	case more.Kind == yaml.SequenceNode && less.Kind == yaml.SequenceNode:
		elements := shapesOf(elementsOf(forms))
		if !slices.ContainsFunc(elements, func(e cue.Value) bool { return e.LookupPath(cue.MakePath(cue.Str("name").Required())).Exists() }) {
			return more
		}
		out := &yaml.Node{Kind: yaml.SequenceNode, Line: more.Line, Content: slices.Clone(more.Content)}
		for _, theirs := range less.Content {
			name := field(theirs, "name")
			at := slices.IndexFunc(more.Content, func(ours *yaml.Node) bool {
				n := field(ours, "name")
				return n != nil && name != nil && n.Value == name.Value
			})
			if at < 0 {
				out.Content = append(out.Content, theirs)
			} else {
				out.Content[at] = mergeValue(more.Content[at], theirs, elements, ended)
			}
		}
		return out
	}
	return more
}

// oneForm says whether one of the shapes of a value has every field of n: two alternatives of a value are
// never merged into one another, and a value the schema gives no shape is replaced whole.
func oneForm(forms []cue.Value, n *yaml.Node) bool {
	return slices.ContainsFunc(forms, func(form cue.Value) bool {
		for key := range entries(n) {
			if len(fieldsOf([]cue.Value{form}, key.Value)) == 0 {
				return false
			}
		}
		return true
	})
}

// clears says whether a value takes away what a less specific step supplies: a null does, at a field or an
// entry of a map. At any other key it stays, and the schema judges it; so does what an open value holds (D-DEF-5).
func clears(value *yaml.Node, fields []cue.Value) bool {
	return value.Tag == "!!null" && slices.ContainsFunc(fields, func(f cue.Value) bool {
		return f.IncompleteKind() != cue.TopKind // an open value admits any key, with any value
	})
}

// expand applies the entry default of every map of named entries, and takes out what a null clears. An
// entry default reaches each entry of its map, and, where the schema marks the map as covering a
// declaration, each declared name the map does not write (D-DEF-4, D-DEF-5, D-DEF-6).
func (l *projectLink) expand(n *linkedNode, body *yaml.Node, forms []cue.Value) *yaml.Node {
	n.composed = body
	return l.expandAt(n, body, forms, nil)
}

// expandAt is expand at a place of the body: a field an explicit null clears and that is no map of named entries goes,
// and its place is kept, so that the schema's own default is not put back there (D-DEF-5).
func (l *projectLink) expandAt(n *linkedNode, body *yaml.Node, forms []cue.Value, path []string) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Line: body.Line}
	for key, value := range entries(body) {
		value = resolved(value)
		fields := fieldsOf(forms, key.Value)
		if holdsWords(path) {
			fields = l.entryFields(n, path, key)
		}
		shapes := shapesOf(fields)
		if clears(value, fields) {
			if namesEntries(shapes) {
				// An absent map would take the schema's default again.
				out.Content = append(out.Content, key, &yaml.Node{Kind: yaml.MappingNode, Line: value.Line})
			} else {
				n.cleared = append(n.cleared, append(slices.Clone(path), key.Value))
			}
			continue
		}
		if value.Kind == yaml.MappingNode {
			if entry := field(value, "default"); entry != nil && namesEntries(shapes) {
				value = l.eachEntry(n, value, entry, shapes, covers(fields), append(slices.Clone(path), key.Value))
			}
			value = l.expandAt(n, value, shapes, append(path, key.Value))
		}
		out.Content = append(out.Content, key, value)
	}
	return out
}

// eachEntry gives each entry of value, a map at path, the fields of its entry default that it does not write. A map of
// capabilities has the entry defaults of several steps, the more specific first, and a null ends them.
func (l *projectLink) eachEntry(n *linkedNode, value, entry *yaml.Node, shapes []cue.Value, covered, path []string) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Line: value.Line}
	written := map[string]bool{}
	for name, own := range entries(value) {
		if written[name.Value] = true; name.Value == "default" {
			continue
		}
		if holdsWords(path) {
			ended := map[*yaml.Node]bool{}
			for key, entry := range entries(value) {
				if key.Value == "default" {
					own = misspelled(l.mergeInto(n, path, name, key, own, entry, ended), entry, shapesOf(l.entryFields(n, path, key)))
				}
			}
		} else {
			forms := shapesOf(fieldsOf(shapes, name.Value))
			own = misspelled(mergeValue(own, entry, forms, map[*yaml.Node]bool{}), entry, forms)
		}
		out.Content = append(out.Content, name, own)
	}
	for _, name := range l.declared(n, covered) {
		if !written[name.Value] && entry.Tag != "!!null" {
			written[name.Value] = true
			out.Content = append(out.Content, name, entry)
		}
	}
	return out
}

// misspelled is own with the fields of its entry default that no form has, at every depth, so that the judge refuses
// them there: a default that fits no form as a whole is left out, and a wrong field must not go with it (D-DEF-4).
func misspelled(own, def *yaml.Node, forms []cue.Value) *yaml.Node {
	own, def = resolved(own), resolved(def)
	if len(forms) == 0 || own.Kind != yaml.MappingNode || def.Kind != yaml.MappingNode {
		return own
	}
	out := *own
	out.Content = slices.Clone(own.Content)
	for key, value := range entries(def) {
		fields := fieldsOf(forms, key.Value)
		at := 0
		for at < len(out.Content) && out.Content[at].Value != key.Value {
			at += 2
		}
		switch {
		case at < len(out.Content):
			out.Content[at+1] = misspelled(out.Content[at+1], value, shapesOf(fields))
		case len(fields) == 0 && !slices.ContainsFunc(forms, func(f cue.Value) bool { return f.Allows(cue.Str(key.Value)) }):
			out.Content = append(out.Content, key, value)
		}
	}
	return &out
}

// declared are the names a deployment declares for what a map covers: of what it provides, those of its composed
// body, so also its own and those of a default, and none that is taken back; of anything else, those of its stack in
// stack order (D-DEF-6).
func (l *projectLink) declared(n *linkedNode, path []string) []*yaml.Node {
	if len(path) == 0 {
		return nil
	}
	var bodies []*yaml.Node
	if path[0] == "provide" {
		bodies = []*yaml.Node{n.composed}
	} else {
		for _, candy := range l.stacks[n] {
			bodies = append(bodies, candy.Resolved)
		}
	}
	var names []*yaml.Node
	for _, at := range bodies {
		for _, step := range path {
			if at = field(at, step); at == nil {
				break
			}
		}
		if at == nil {
			continue
		}
		for name, value := range entries(at) {
			if name.Value != "default" && resolved(value).Tag != "!!null" {
				names = append(names, name)
			}
		}
	}
	return names
}

// covers is where the declarations stand that the @covers marking of a field names (DESIGN pattern S9): `provide=<type>`
// the provides of that capability type, `declare=<field>` the entries of that field.
func covers(fields []cue.Value) []string {
	for _, field := range fields {
		if a := field.Attribute("covers"); a.Err() == nil {
			kind, name, _ := strings.Cut(a.Contents(), "=")
			if kind == "declare" {
				return []string{name}
			}
			return []string{kind, name}
		}
	}
	return nil
}

// namesEntries says whether a value is a map of named entries: one of its shapes takes any name and has no
// field `default` of its own.
func namesEntries(shapes []cue.Value) bool {
	return slices.ContainsFunc(shapes, func(shape cue.Value) bool {
		declared, err := declaredFields(shape)
		_, own := declared["default"]
		return err == nil && !own && len(fieldsOf([]cue.Value{shape}, "default")) > 0
	})
}

// schemaDefault is the last step of the chain, the schema's own defaults: those of the maps that cover a
// declaration, which hold an entry default. Every other one is a value the schema fills in itself.
func schemaDefault(forms []cue.Value) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode}
	for _, form := range forms {
		fields, err := declaredFields(form)
		if err != nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			value := fields[name]
			if field(out, name) != nil || covers([]cue.Value{value}) == nil {
				continue
			}
			var entry map[string]map[string]any
			if d, ok := value.Default(); ok && d.Decode(&entry) == nil && len(entry) > 0 {
				var n yaml.Node
				if n.Encode(entry) == nil {
					out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, &n)
				}
			}
		}
	}
	return out
}

func mapping(key, value *yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Line: key.Line, Content: []*yaml.Node{key, value}}
}
