package main

import (
	"iter"
	"slices"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// checkIntent is the intent of the steps that write a verb (D-VERB-5).
const checkIntent = "check"

// writtenWords returns every word of a plugin a document writes: the kinds of its nodes, and in their
// bodies the verbs, capability types and drivers where the composed schema has them stand.
func (t kindTable) writtenWords(doc *parsedDocument) documentWords {
	words := documentWords{Document: doc.File, Words: t.directiveWords(doc)}
	for _, n := range doc.Nodes {
		for n := range n.all() {
			words.Words = append(words.Words, t.nodeWords(n)...)
		}
	}
	slices.SortStableFunc(words.Words, func(a, b spec.WordUse) int { return int(a.Line - b.Line) })
	return words
}

// directiveWords are the words the directives of a document write.
func (t kindTable) directiveWords(doc *parsedDocument) []spec.WordUse {
	var words wordUses
	for name, value := range doc.Directives {
		schemaWalk{table: t, word: words.add}.value(value, shapesOf(fieldsOf([]cue.Value{t.document}, name)))
	}
	return words
}

// nodeWords are the words a node itself writes, its kind first, and none of a node inside or beside it.
func (t kindTable) nodeWords(n *documentNode) []spec.WordUse {
	words := wordUses{{Class: "kind", Word: spec.Word(n.Kind), Line: spec.Line(n.Line)}}
	schemaWalk{table: t, word: words.add}.mapping(n.Body, n.forms)
	return words
}

// wordUses collects words where a walk finds them.
type wordUses []spec.WordUse

func (u *wordUses) add(class string, word *yaml.Node) {
	*u = append(*u, spec.WordUse{Class: class, Word: spec.Word(word.Value), Line: spec.Line(word.Line)})
}

// all is the node and every node written inside and beside it.
func (n *documentNode) all() iter.Seq[*documentNode] {
	return func(yield func(*documentNode) bool) { n.each(yield) }
}

func (n *documentNode) each(yield func(*documentNode) bool) bool {
	if n == nil {
		return true
	}
	if !yield(n) {
		return false
	}
	for _, placed := range [][]*documentNode{n.Inner, n.Beside} {
		for _, p := range placed {
			if !p.each(yield) {
				return false
			}
		}
	}
	return true
}

// schemaWalk goes through a written body beside its shapes in the composed schema, and reports what the
// schema says a written value is: a plugin's word, a reference to a node of one of some kinds, a step, or a file.
type schemaWalk struct {
	table     kindTable
	word      func(class string, word *yaml.Node)
	reference func(ref *yaml.Node, kinds []string)
	step      func(step *yaml.Node)
	file      func(path, file *yaml.Node)
	relPath   func(path *yaml.Node)
	scalar    func(value *yaml.Node, fields []cue.Value) // each one that stands in a field or a list, with what the schema says of it
	field     string                                     // the field the value stands in
}

// written goes through the value of a field or an element of a list, fields being what the schema says of it.
func (w schemaWalk) written(n *yaml.Node, fields []cue.Value) {
	n = resolved(n)
	if w.scalar != nil && n.Kind == yaml.ScalarNode {
		w.scalar(n, fields)
	}
	w.value(n, shapesOf(fields))
}

// value goes through one written value, forms being the shapes the schema gives it.
func (w schemaWalk) value(n *yaml.Node, forms []cue.Value) {
	n = resolved(n)
	if slices.ContainsFunc(forms, isDriver) {
		for _, driver := range entriesAndMerged(n) {
			w.saw("driver", driver)
		}
		return
	}
	switch n.Kind {
	case yaml.MappingNode:
		w.mapping(n, forms)
	case yaml.SequenceNode:
		elements := elementsOf(forms)
		for _, element := range n.Content {
			w.written(element, elements)
		}
	}
}

func (w schemaWalk) saw(class string, word *yaml.Node) {
	if w.word != nil {
		w.word(class, word)
	}
}

func (w schemaWalk) refers(ref *yaml.Node, kinds []string) {
	if w.reference != nil && len(kinds) > 0 {
		w.reference(ref, kinds)
	}
}

func (w schemaWalk) mapping(n *yaml.Node, forms []cue.Value) {
	types, verbs := slices.ContainsFunc(forms, keysAreTypes), false
	if slices.ContainsFunc(forms, isStep) {
		if w.step != nil {
			w.step(n)
		}
		// A step is the alternative of its intent (D-LOAD-5).
		for key := range entriesAndMerged(n) {
			verbs = verbs || key.Value == checkIntent
			if step, ok := w.table.steps[key.Value]; ok {
				forms = shapesOf([]cue.Value{step})
			}
		}
	}
	for key, value := range entriesAndMerged(n) {
		common, ok := w.table.checkField[key.Value]
		if verbs && !ok {
			w.saw("verb", key)
			w.field = key.Value
			if input, ok := w.table.verbs[key.Value]; ok {
				w.written(value, []cue.Value{input})
			}
			continue
		}
		if types && key.Value == string(ClassHost) {
			continue // core's own rows, which the schema names (D-ROLE-7, D-CAP-2)
		}
		if types && slices.Contains(spec.ProviderClasses, key.Value) {
			w.roleWords(key.Value, value)
			continue
		}
		if types {
			w.saw("type", key)
			for name := range entriesAndMerged(resolved(value)) {
				if w.table.driverTypes[key.Value] {
					w.saw("driver", name)
				}
				w.refers(name, w.table.typeRefs[key.Value])
			}
		}
		fields := fieldsOf(forms, key.Value)
		if w.scalar != nil && len(fields) == 0 {
			// A name no entry can have is one more error of the load, and its value stands where an entry's does.
			fields = entriesOf(forms)
		}
		if verbs {
			fields = []cue.Value{common}
		}
		if w.file != nil && slices.ContainsFunc(fields, isFile) {
			w.file(key, resolved(value))
		}
		if w.relPath != nil && slices.ContainsFunc(fields, isRelPath) {
			for path := range scalars(value) {
				w.relPath(path)
			}
		}
		if kinds := referenceKinds(fields); len(kinds) > 0 {
			for ref := range scalars(value) {
				w.refers(ref, kinds)
			}
			continue
		}
		w.field = key.Value
		w.written(value, fields)
	}
}

// mergeTag is what the parser says of the key `<<`, which takes the entries of another mapping in.
const mergeTag = "!!merge"

// merged are the mappings a merge key brings in, one or a list of them. What each writes counts as if it stood where the
// key does.
func merged(value *yaml.Node) []*yaml.Node {
	if value.Kind == yaml.MappingNode {
		return []*yaml.Node{value}
	}
	var from []*yaml.Node
	for _, each := range value.Content {
		from = append(from, resolved(each))
	}
	return from
}

// entriesAndMerged are the entries of a mapping, and those which a merge key brings in.
func entriesAndMerged(n *yaml.Node) iter.Seq2[*yaml.Node, *yaml.Node] {
	return func(yield func(key, value *yaml.Node) bool) { eachEntry(n, yield) }
}

func eachEntry(n *yaml.Node, yield func(key, value *yaml.Node) bool) bool {
	for key, value := range entries(n) {
		if key.Tag != mergeTag {
			if !yield(key, value) {
				return false
			}
			continue
		}
		for _, from := range merged(value) {
			if !eachEntry(from, yield) {
				return false
			}
		}
	}
	return true
}

// roleWords reports the words under a role word, which is core's own (D-CAP-2). What a node needs there are words of
// that role; what it provides are the plugin's own, which it names without its namespace (D-PLUG-7). An api it uses may
// have no owner (D-API-2).
func (w schemaWalk) roleWords(role string, value *yaml.Node) {
	for name := range entriesAndMerged(resolved(value)) {
		if w.field != "provide" && (w.field != "use" || role != string(ClassAPI)) {
			w.saw(role, name)
		}
	}
}

// referenceKinds are the kinds the @ref attribute of a field lists (DESIGN pattern S9, a reference field).
func referenceKinds(fields []cue.Value) []string {
	var kinds []string
	for _, field := range fields {
		for _, a := range field.Attributes(cue.FieldAttr) {
			for i := 0; a.Name() == "ref" && i < a.NumArgs(); i++ {
				if kind, _ := a.Arg(i); !slices.Contains(kinds, kind) {
					kinds = append(kinds, kind)
				}
			}
		}
	}
	return kinds
}

// scalars are the written values of a reference field: the reference, or each one of a list or a map.
func scalars(n *yaml.Node) iter.Seq[*yaml.Node] {
	return func(yield func(*yaml.Node) bool) { eachScalar(resolved(n), yield) }
}

func eachScalar(n *yaml.Node, yield func(*yaml.Node) bool) bool {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Tag == "!!null" || yield(n)
	case yaml.SequenceNode:
		for _, element := range n.Content {
			if !eachScalar(resolved(element), yield) {
				return false
			}
		}
	case yaml.MappingNode:
		for _, value := range entries(n) {
			if !eachScalar(resolved(value), yield) {
				return false
			}
		}
	}
	return true
}

// keysAreTypes says whether the keys of a shape are capability types, which its @word attribute states.
func keysAreTypes(shape cue.Value) bool {
	return slices.ContainsFunc(shape.Attributes(cue.DeclAttr), func(a cue.Attribute) bool {
		return a.Name() == "word" && a.Contents() == "type"
	})
}

// isStep says whether a value is a step, isFile whether it is a file, isRelPath whether it is a path below a root
// (D-SCH-7), and isDriver whether its fields are drivers by subsystem.
func isStep(v cue.Value) bool    { return refersTo(v, "#Step", "#DeploymentStep", "#LabelStep") }
func isFile(v cue.Value) bool    { return refersTo(v, "#File") }
func isRelPath(v cue.Value) bool { return refersTo(v, "#RelPath") }
func isDriver(v cue.Value) bool  { return refersTo(v, "#Driver") }

// refersTo says whether a value is one of the definitions, or that and something more.
func refersTo(v cue.Value, definitions ...string) bool {
	if _, path := v.ReferencePath(); slices.Contains(definitions, path.String()) {
		return true
	}
	op, args := v.Expr()
	return op == cue.AndOp && slices.ContainsFunc(args, func(arg cue.Value) bool { return refersTo(arg, definitions...) })
}

// admits says whether a value is the definition, or one of several things and the definition is one of them.
func admits(v cue.Value, definition string) bool {
	if refersTo(v, definition) {
		return true
	}
	for _, at := range []cue.Value{v, cue.Dereference(v)} {
		if op, args := at.Expr(); op == cue.OrOp {
			return slices.ContainsFunc(args, func(arg cue.Value) bool { return admits(arg, definition) })
		}
	}
	return false
}

// fieldsOf is a field as each of forms declares it.
func fieldsOf(forms []cue.Value, name string) []cue.Value {
	var out []cue.Value
	for _, form := range forms {
		for _, selector := range []cue.Selector{cue.Str(name).Optional(), cue.AnyString} {
			if field := form.LookupPath(cue.MakePath(selector)); field.Exists() {
				out = append(out, field)
				break
			}
		}
	}
	return out
}

// entriesOf is what each of forms declares for the names it does not know.
func entriesOf(forms []cue.Value) []cue.Value {
	var out []cue.Value
	for _, form := range forms {
		declared, err := declaredFields(form)
		if err != nil {
			continue // it is no struct, and has no entries
		}
		name := "a"
		for _, known := declared[name]; known; _, known = declared[name] {
			name += "a"
		}
		out = append(out, fieldsOf([]cue.Value{form}, name)...)
	}
	return out
}

// elementsOf are the shapes the elements of a list may have. A list with a default has those of what may be written
// in its place.
func elementsOf(lists []cue.Value) []cue.Value {
	var out []cue.Value
	element := func(list cue.Value) bool {
		e := list.LookupPath(cue.MakePath(cue.AnyIndex))
		if e.Exists() {
			out = append(out, e)
		}
		return e.Exists()
	}
	for _, list := range lists {
		if !element(list) {
			_, written := list.Expr()
			for _, form := range written {
				element(form)
			}
		}
	}
	return out
}

// shapesOf are the alternatives of each of values; one that is no struct is its own.
func shapesOf(values []cue.Value) []cue.Value {
	var out []cue.Value
	for _, v := range values {
		if isDriver(v) || isStep(v) {
			out = append(out, v)
			continue
		}
		at := cue.Dereference(v)
		forms, err := bodyForms(at)
		if keysAreTypes(at) || err != nil || at.IncompleteKind()&cue.StructKind == 0 {
			out = append(out, at)
			continue
		}
		for _, form := range forms {
			out = append(out, cue.Dereference(form))
		}
	}
	return out
}
