package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	cueerrors "cuelang.org/go/cue/errors"
	"go.yaml.in/yaml/v4"
)

// schemaJudge unifies written values with their definitions and says, at the line of each value, what the
// schema refuses. Of a union it judges a value by the alternative whose tag the author wrote, and never
// tells of the others (D-LOAD-5).
type schemaJudge struct {
	ctx        *cue.Context
	file, name string
	errs       []error
}

// judgeName says whether a node may have its name where it stands (D-SCH-6).
func (n *linkedNode) judgeName() error {
	table := n.Project.kinds
	if _, ok := table.Kinds[n.Name]; !ok && table.names(n) {
		return nil
	}
	return fmt.Errorf("%s: %s: %q cannot name a node here: a name is in lower case, its words joined by single hyphens, and is no kind word, no directive and no field of what it stands in; `check-` is the prefix of a check instance", n.at(), n.Identity, n.Name)
}

// judge unifies the body of a node, its defaults applied, with the definition its kind selects.
func (n *linkedNode) judge() error {
	j := schemaJudge{ctx: n.Project.kinds.ctx, file: n.File, name: n.Identity}
	table := n.Project.kinds
	forms, declared := n.shapes(), table.Kinds[n.Kind].forms
	if n.Parent != nil && !n.IsBeside {
		declared = forms
	} else if table.Kinds[n.Kind].OnlyInner {
		j.fail(&yaml.Node{Line: n.Line}, "", "a node of the kind %s stands inside another node only", n.Kind)
	}
	// n.forms hold what the node writes, and not which field tells one alternative from another.
	j.chosen(n.own, declared, "")
	if len(j.errs) == 0 {
		j.value(n.own, forms, "")
	}
	for _, e := range n.lent {
		at := schemaJudge{ctx: e.table.ctx, file: e.file, name: n.Identity}
		at.value(e.value, e.shapes(), strings.Join(e.path, "."))
		j.errs = append(j.errs, at.errs...)
	}
	return errors.Join(j.errs...)
}

// shapes are the forms the body of a node may have where it stands.
func (n *linkedNode) shapes() []cue.Value {
	if n.Parent != nil && !n.IsBeside {
		return n.Project.kinds.Kinds[n.Kind].inner
	}
	return n.forms
}

// completed is the resolved body with the schema's own default of each field that no step of the chain gives, the last
// step of D-DEF-3. What a schema refuses stays as it is, and judge says what is wrong with it.
func (n *linkedNode) completed() (map[string]any, error) {
	full, err := completedBy(n.Project.kinds.ctx, n.shapes(), n.own)
	if err != nil {
		return nil, err
	}
	body, _ := full.(map[string]any)
	for _, e := range n.lent {
		value, err := completedBy(e.table.ctx, e.shapes(), e.value)
		if err != nil {
			return nil, err
		}
		put(body, e.path, value)
	}
	// A field an explicit null cleared does not take the schema's own default again (D-DEF-5).
	for _, path := range n.cleared {
		clearPath(body, path)
	}
	return body, nil
}

// completedBy is a written value with the defaults of the first of shapes that takes it.
func completedBy(ctx *cue.Context, shapes []cue.Value, value *yaml.Node) (any, error) {
	body, err := plain(value)
	if err != nil {
		return nil, err
	}
	written := ctx.Encode(body, cue.NilIsAny(false))
	for _, shape := range shapes {
		v := shape.Unify(written)
		if v.Validate(cue.Concrete(true)) != nil {
			continue
		}
		var full any
		if err := v.Decode(&full); err != nil {
			return nil, err
		}
		of, _ := full.(map[string]any)
		for name, value := range of {
			// An empty map takes the entry default of the schema again, and its entries are written already (D-DEF-6).
			if covers(fieldsOf([]cue.Value{shape}, name)) != nil {
				entries, _ := value.(map[string]any)
				delete(entries, "default")
			}
		}
		return full, nil
	}
	return body, nil
}

// names says whether the schema lets a node have its name where it stands.
func (t kindTable) names(n *linkedNode) bool {
	if n.Parent == nil {
		return t.document.LookupPath(cue.MakePath(cue.Str(n.Name).Optional())).Exists()
	}
	name := t.ctx.Encode(n.Name)
	if n.Parent.Kind == defaultKind {
		return t.innerName.Unify(name).Err() == nil
	}
	return !t.deployField[n.Name] && t.name.Unify(name).Err() == nil
}

// judge unifies every directive of a document with its definition.
func (d *parsedDocument) judge(t kindTable) error {
	j := schemaJudge{ctx: t.ctx, file: d.File}
	for _, word := range slices.Sorted(maps.Keys(d.Directives)) {
		written, shapes := d.Directives[word], alternatives(fieldsOf([]cue.Value{t.document}, word))
		if word == "default" {
			written = withoutNulls(written, shapes)
		}
		before := len(j.errs)
		if j.value(written, shapes, word); len(j.errs) > before {
			j.errs[len(j.errs)-1] = otherForm(word, j.errs[len(j.errs)-1])
		}
	}
	return errors.Join(j.errs...)
}

// withoutNulls is a default without the nulls that clear something, for no shape names a null (D-DEF-5).
func withoutNulls(n *yaml.Node, shapes []cue.Value) *yaml.Node {
	n = resolved(n)
	if n.Kind != yaml.MappingNode {
		return n
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Line: n.Line}
	for key, value := range entries(n) {
		fields := fieldsOf(shapes, key.Value)
		if !clears(resolved(value), fields) {
			out.Content = append(out.Content, key, withoutNulls(value, alternatives(fields)))
		}
	}
	return out
}

func (j *schemaJudge) fail(at *yaml.Node, path, format string, args ...any) {
	where := strings.Trim(j.name+": "+path, ": ")
	j.errs = append(j.errs, fmt.Errorf("%s:%d: %s: %s", j.file, at.Line, where, fmt.Sprintf(format, args...)))
}

// value judges one written value. Only one the schema refuses is taken apart, to find the part at fault.
func (j *schemaJudge) value(n *yaml.Node, shapes []cue.Value, path string) {
	n = resolved(n)
	refusal := j.refused(n, shapes)
	if refusal == nil {
		return
	}
	before := len(j.errs)
	switch n.Kind {
	case yaml.MappingNode:
		j.mapping(n, shapes, path)
	case yaml.SequenceNode:
		elements := elementsOf(shapes)
		for i, element := range n.Content {
			if len(elements) > 0 {
				j.value(element, alternatives(elements), fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	if len(j.errs) == before {
		// No part of it is at fault: the value is, or a rule over several of its fields.
		j.fail(n, path, "%s", reason(n, refusal, shapes))
	}
}

func (j *schemaJudge) mapping(n *yaml.Node, shapes []cue.Value, path string) {
	shape, ok := j.chosen(n, shapes, path)
	if !ok {
		return
	}
	written := map[string]bool{}
	for key, value := range entries(n) {
		written[key.Value] = true
		fields := fieldsOf([]cue.Value{shape}, key.Value)
		if len(fields) == 0 {
			declared, _ := declaredFields(shape)
			j.fail(key, path, "%q is no field here%s", key.Value, nearest(key.Value, names(declared)))
			continue
		}
		j.value(value, alternatives(fields), strings.TrimPrefix(path+"."+key.Value, "."))
	}
	for _, name := range required(shape) {
		if !written[name] {
			j.fail(n, path, "%q is missing", name)
		}
	}
}

// chosen is the alternative a mapping is written as: the one that has each of its tags written. A mapping
// that has none, or several, is refused with the tags it could be told apart by.
func (j *schemaJudge) chosen(n *yaml.Node, shapes []cue.Value, path string) (cue.Value, bool) {
	shapes = slices.DeleteFunc(slices.Clone(shapes), func(v cue.Value) bool { return v.IncompleteKind()&cue.StructKind == 0 })
	if len(shapes) == 0 {
		return cue.Value{}, false
	}
	wrote := func(tag string) bool { return field(n, tag) != nil }
	most := func(shapes []cue.Value, score func(cue.Value) int) []cue.Value {
		best := 0
		for _, shape := range shapes {
			best = max(best, score(shape))
		}
		return slices.DeleteFunc(slices.Clone(shapes), func(v cue.Value) bool { return score(v) < best })
	}
	written := func(v cue.Value) int { return count(tags(shapes, v), wrote) }
	whole := slices.DeleteFunc(slices.Clone(shapes), func(v cue.Value) bool {
		return len(tags(shapes, v)) == 0 || written(v) < len(tags(shapes, v))
	})
	left := most(shapes, written)
	if len(whole) > 0 {
		left = whole
	}
	if at := slices.IndexFunc(left, func(v cue.Value) bool { return len(tags(shapes, v)) == 0 }); at >= 0 && len(left) > 1 {
		return j.untagged(n, left, at, path)
	}
	// Alternatives of the same tags differ by what is written beside them.
	var apart []string
	for _, shape := range left {
		apart = append(apart, tags(left, shape)...)
	}
	if len(apart) > 0 && (len(whole) != 1 || written(left[0]) == 0) {
		slices.Sort(apart)
		j.fail(n, path, "exactly one of: %s", strings.Join(slices.Compact(apart), ", "))
		return cue.Value{}, false
	}
	return most(left, func(v cue.Value) int { return declares(v, n) })[0], true
}

// untagged is the alternative at of shapes, which has no tag of its own, for a mapping that writes no tag of
// another: it has to write a field only that one declares. Where no field tells the forms apart, as beside a form of
// named entries only, the mapping is the form that takes the most of its keys, and its own fields are judged.
func (j *schemaJudge) untagged(n *yaml.Node, shapes []cue.Value, at int, path string) (cue.Value, bool) {
	others := slices.Delete(slices.Clone(shapes), at, at+1)
	var own, tag []string
	fields, _ := declaredFields(shapes[at])
	for name := range fields {
		if len(fieldsOf(others, name)) == 0 {
			own = append(own, name)
		}
	}
	if slices.ContainsFunc(own, func(name string) bool { return field(n, name) != nil }) {
		return shapes[at], true
	}
	for _, other := range others {
		tag = append(tag, tags(shapes, other)...)
	}
	slices.Sort(own)
	slices.Sort(tag)
	if len(own) == 0 || len(tag) == 0 {
		return slices.MaxFunc(shapes, func(a, b cue.Value) int { return cmp.Compare(declares(a, n), declares(b, n)) }), true
	}
	j.fail(n, path, "write %s, or a field of the form without it: %s", strings.Join(slices.Compact(tag), " or "), strings.Join(own, ", "))
	return cue.Value{}, false
}

// tags are the fields a shape demands and not every one of shapes does.
func tags(shapes []cue.Value, shape cue.Value) []string {
	return slices.DeleteFunc(required(shape), func(name string) bool {
		return !slices.ContainsFunc(shapes, func(v cue.Value) bool { return !slices.Contains(required(v), name) })
	})
}

func count(names []string, is func(string) bool) int {
	n := 0
	for _, name := range names {
		if is(name) {
			n++
		}
	}
	return n
}

// declares counts the written keys a shape has a field for.
func declares(shape cue.Value, n *yaml.Node) int {
	count := 0
	for key := range entries(n) {
		count += len(fieldsOf([]cue.Value{shape}, key.Value))
	}
	return count
}

// required are the fields a shape demands.
func required(shape cue.Value) []string {
	it, err := shape.Fields(cue.Optional(true))
	if err != nil {
		return nil
	}
	var out []string
	for it.Next() {
		if it.Selector().ConstraintType() == cue.RequiredConstraint {
			out = append(out, it.Selector().Unquoted())
		}
	}
	return out
}

// alternatives are the shapes of values, those of a step and of a driver with them.
func alternatives(values []cue.Value) []cue.Value {
	var out []cue.Value
	for _, v := range values {
		at := cue.Dereference(v)
		forms, err := bodyForms(at)
		if err != nil || at.IncompleteKind()&cue.StructKind == 0 {
			forms = []cue.Value{at}
		}
		out = append(out, forms...)
	}
	return out
}

// refused is why every one of shapes refuses a written value; nil when it is of one of them. A mapping that
// more than one could still take is of none.
func (j *schemaJudge) refused(n *yaml.Node, shapes []cue.Value) error {
	value, err := plain(n)
	if err != nil {
		return err
	}
	var refusal, open error
	taken := false
	for _, shape := range shapes {
		v := shape.Unify(j.ctx.Encode(value, cue.NilIsAny(false)))
		err := v.Validate(cue.Concrete(true))
		switch {
		case err == nil:
			taken = true
		case v.Validate() == nil:
			open = err
		case refusal == nil:
			refusal = err
		}
	}
	switch {
	case open != nil && n.Kind == yaml.MappingNode:
		return open
	case taken:
		return nil
	case refusal == nil:
		return open
	}
	return refusal
}

// reason says why a value is refused: the words it could be, or the last of what CUE says, which names the
// rule it breaks.
func reason(n *yaml.Node, err error, shapes []cue.Value) string {
	words, kinds := make([]string, 0, len(shapes)), cue.BottomKind
	for _, shape := range shapes {
		words = append(words, wordsOf(shape)...)
		kinds |= shape.IncompleteKind()
	}
	if n.Kind == yaml.MappingNode && kinds&cue.StructKind == 0 {
		return "is a mapping, where none can be"
	}
	if n.Kind == yaml.SequenceNode && kinds&cue.ListKind == 0 {
		return "is a list, where none can be"
	}
	if n.Kind == yaml.ScalarNode && kinds&^(cue.StructKind|cue.ListKind) == 0 {
		return fmt.Sprintf("is a single value, where only a %v can be", strings.NewReplacer("struct", "mapping", "(", "", ")", "", "|", " or a ").Replace(kinds.String()))
	}
	if len(words) > 1 {
		slices.Sort(words)
		return "is none of: " + strings.Join(slices.Compact(words), ", ")
	}
	all := cueerrors.Errors(err)
	if len(all) == 0 {
		return err.Error()
	}
	format, args := all[len(all)-1].Msg()
	return fmt.Sprintf(format, args...)
}

// wordsOf are the words a value is one of.
func wordsOf(v cue.Value) []string {
	if word, err := v.String(); err == nil {
		if _, alternatives := v.Default(); !alternatives {
			return []string{word}
		}
	}
	op, args := v.Eval().Expr()
	if op != cue.OrOp {
		return nil
	}
	var out []string
	for _, arg := range args {
		out = append(out, wordsOf(arg)...)
	}
	return out
}

// clearPath takes away the field at path of a decoded body, where an explicit null cleared it (D-DEF-5).
func clearPath(full map[string]any, path []string) {
	for len(path) > 1 {
		next, ok := full[path[0]].(map[string]any)
		if !ok {
			return
		}
		full, path = next, path[1:]
	}
	if len(path) == 1 {
		delete(full, path[0])
	}
}
