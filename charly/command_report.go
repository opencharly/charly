package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/encoding/jsonschema"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// hostCommandRow answers `get command`: every command somebody can type here, as its definition says it (D-PROTO-25).
func hostCommandRow(ctx context.Context, headerJSON []byte) ([]spec.CommandReport, error) {
	call, err := permitStore(ctx, "command", headerJSON)
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	project, _, err := projectOfCommands()
	if err != nil {
		return nil, fmt.Errorf("command: %w", err)
	}
	return commandReports(ctx, project.commands())
}

// commandReports is an entry for each command, ordered by namespace, word and path. One that cannot be read is an error
// and not a gap that nobody sees. It ends with ctx.
func commandReports(ctx context.Context, served map[string]commandServing) ([]spec.CommandReport, error) {
	reports := []spec.CommandReport{}
	var errs error
	for _, word := range slices.Sorted(maps.Keys(served)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		of, err := served[word].reports(word)
		reports, errs = append(reports, of...), errors.Join(errs, err)
	}
	if errs != nil {
		return nil, callerror.Errorf("unmet", "command: %s", errs)
	}
	slices.SortFunc(reports, func(a, b spec.CommandReport) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Word, b.Word), cmp.Compare(a.Path, b.Path))
	})
	return reports, nil
}

// reports are the entries of the commands of one word.
func (s commandServing) reports(word string) ([]spec.CommandReport, error) {
	if s.Err != nil {
		return nil, fmt.Errorf("%q %w", typedName(word), s.Err)
	}
	definition, err := definedCommand(s.Plugin, word)
	if err != nil {
		return nil, err
	}
	namespace, name, ok := strings.Cut(word, ".")
	if !ok {
		namespace, name = "", word
	}
	var reports []spec.CommandReport
	for _, row := range definition.calls() {
		report, err := row.report()
		if err != nil {
			return nil, fmt.Errorf("command %q: %w", strings.Join(append([]string{typedName(word)}, row.Path...), " "), err)
		}
		report.Namespace, report.Word, report.Summary = spec.Name(namespace), spec.KeyWord(name), spec.Text(cmp.Or(definition.Summary, undescribed(word)))
		report.Description = cmp.Or(report.Description, report.Summary)
		reports = append(reports, report)
	}
	return reports, nil
}

// calls are the commands of the word, one for a definition that is a list `args`.
func (d commandDefinition) calls() []commandRow {
	if len(d.Rows) == 0 {
		return []commandRow{d.Open}
	}
	return d.Rows
}

func (r commandRow) report() (spec.CommandReport, error) {
	argument, err := r.jsonSchema()
	place := make([]spec.ArgumentName, len(r.Place))
	for i, name := range r.Place {
		place[i] = spec.ArgumentName(name)
	}
	return spec.CommandReport{
		Path: spec.CommandPath(strings.Join(r.Path, " ")), Description: spec.Text(r.Text), Argument: argument,
		Place: place, Rest: spec.ArgumentName(r.Rest), Deadline: durationText(r.Deadline), Mutates: r.Mutates,
	}, err
}

// jsonSchema is the JSON Schema of the arguments, with the doc comment and the default of each (D-PROTO-25). CUE's
// generator has the type of each; the defaults are those core fills in. Required is what no other argument makes needless:
// JSON Schema gets no condition, and core says what is missing beside the values of a call.
func (r commandRow) jsonSchema() (spec.Opaque, error) {
	types := schemaTypes{row: r}
	made := make([]func([]map[string]any) map[string]any, len(r.Fields))
	for i, a := range r.Fields {
		made[i] = types.of(a.Type, a.Name)
	}
	exprs, shared, err := jsonschema.GenerateMany(types.taken, "#/$defs", schemaConfig)
	if err != nil {
		return nil, err
	}
	schemas := make([]map[string]any, len(exprs))
	for i, expr := range exprs {
		if schemas[i], err = asJSON(expr); err != nil {
			return nil, err
		}
	}
	bare, err := r.values(nil)
	if err != nil {
		return nil, err
	}
	properties, required := map[string]any{}, []string{}
	for i, a := range r.Fields {
		property := made[i](schemas)
		if a.Text != "" { // only a list `args` may be without one
			property["description"] = a.Text
		}
		if a.flag() {
			property["default"] = false
		} else if a.Default.Exists() {
			property["default"] = a.Default
		}
		if _, there := bare[a.Name]; !there && a.Required {
			required = append(required, a.Name)
		}
		properties[a.Name] = property
	}
	schema := spec.Opaque{"$schema": jsonschema.VersionDraft2020_12.String(), "type": "object", "properties": properties,
		"required": required, "additionalProperties": false}
	if len(shared) > 0 {
		defs := map[string]any{}
		for name, expr := range shared {
			if defs[name], err = asJSON(expr); err != nil {
				return nil, err
			}
		}
		schema["$defs"] = defs
	}
	return schema, nil
}

var schemaConfig = &jsonschema.GenerateConfig{DescriptionFunc: func(cue.Value) string { return "" }}

// schemaTypes collects the types whose schema CUE's generator makes, all at once, so that they share their definitions.
type schemaTypes struct {
	row   commandRow
	taken []cue.Value
}

// of gives the schema of a type once the generator has made those it takes. It takes no type that refers to another
// argument, and of a list with several rules only each alone. Such a type is taken apart: another argument stands for its
// own type, and what JSON Schema has no word for is named in a comment. So the schema refuses nothing that core takes.
func (t *schemaTypes) of(v cue.Value, within ...string) func([]map[string]any) map[string]any {
	op, parts := cue.Dereference(v).Expr()
	refers := t.refers(v)
	if !refers && (op != cue.AndOp || v.IncompleteKind() != cue.ListKind) {
		if _, err := jsonschema.Generate(v, schemaConfig); err == nil {
			return t.take(v)
		}
	}
	if _, path := v.ReferencePath(); refers && len(path.Selectors()) > 0 {
		last := path.Selectors()[len(path.Selectors())-1]
		if last.LabelType() != cue.StringLabel || slices.Contains(within, last.Unquoted()) {
			return unsaid(v)
		}
		a, _ := t.row.argument(last.Unquoted())
		return t.of(a.Type, append(within, a.Name)...)
	}
	switch op {
	case cue.AndOp:
		return t.joined(allOf, parts, within)
	case cue.OrOp:
		return t.joined(anyOf, parts, within)
	}
	literal, ok := v.Syntax(cue.Raw()).(*ast.ListLit)
	if !ok {
		return unsaid(v)
	}
	if slices.ContainsFunc(literal.Elts, isComprehension) { // its elements are known only when the others are typed
		return unsaid("a list with an if or a for")
	}
	return t.list(v, within)
}

// take leaves a type to the generator.
func (t *schemaTypes) take(v cue.Value) func([]map[string]any) map[string]any {
	at := len(t.taken)
	t.taken = append(t.taken, v)
	return func(made []map[string]any) map[string]any {
		schema := maps.Clone(made[at])
		if len(schema) == 0 {
			return unsaid(v)(nil)
		}
		if v.IncompleteKind() == cue.StringKind { // the generator leaves it out where only a rule says so
			schema["type"] = "string"
		}
		return schema
	}
}

func isComprehension(e ast.Expr) bool { _, is := e.(*ast.Comprehension); return is }

func (t *schemaTypes) joined(join func([]map[string]any) map[string]any, types []cue.Value, within []string) func([]map[string]any) map[string]any {
	parts := make([]func([]map[string]any) map[string]any, len(types))
	for i, v := range types {
		parts[i] = t.of(v, within...)
	}
	return func(made []map[string]any) map[string]any {
		schemas := make([]map[string]any, len(parts))
		for i, part := range parts {
			schemas[i] = part(made)
		}
		return join(schemas)
	}
}

// list is the schema of a list by its elements: the first ones, and what all others are.
func (t *schemaTypes) list(v cue.Value, within []string) func([]map[string]any) map[string]any {
	var first []cue.Value
	for each, _ := v.List(); each.Next(); {
		first = append(first, each.Value())
	}
	others := v.LookupPath(cue.MakePath(cue.AnyIndex))
	open := others.Exists()
	if open {
		first = append(first, others)
	}
	return t.joined(func(elements []map[string]any) map[string]any {
		list := map[string]any{"type": "array"}
		if open {
			list["items"] = elements[len(elements)-1]
			elements = elements[:len(elements)-1]
		} else {
			list["maxItems"] = len(elements)
		}
		if len(elements) > 0 {
			list["prefixItems"], list["minItems"] = elements, len(elements)
		}
		return list
	}, first, within)
}

// refers says whether another argument stands in a type. No argument is a struct, so `x.y` is none of them.
func (t *schemaTypes) refers(v cue.Value) (found bool) {
	ast.Walk(v.Syntax(cue.Raw()), func(n ast.Node) bool {
		if _, is := n.(*ast.SelectorExpr); is {
			return false
		}
		if ident, is := n.(*ast.Ident); is {
			_, argument := t.row.argument(ident.Name)
			found = found || argument
		}
		return !found
	}, nil)
	return found
}

// unsaid is the schema of what JSON Schema has no word for.
func unsaid(what any) func([]map[string]any) map[string]any {
	return func([]map[string]any) map[string]any {
		return map[string]any{"$comment": fmt.Sprintf("JSON Schema has no word for %v; charly checks it.", what)}
	}
}

// anyOf is the schema of what one of these says.
func anyOf(parts []map[string]any) map[string]any {
	var others []map[string]any
	for _, part := range parts {
		if !slices.ContainsFunc(others, func(o map[string]any) bool { return reflect.DeepEqual(o, part) }) {
			others = append(others, part)
		}
	}
	if len(others) == 1 {
		return others[0]
	}
	return map[string]any{"anyOf": others}
}

// allOf is the schema of what all of these say: one, unless two of them say something of the same thing.
func allOf(parts []map[string]any) map[string]any {
	one, others, said := map[string]any{}, []any{}, map[string]bool{}
	for _, part := range parts {
		var about []string
		for key := range part {
			if key == "prefixItems" {
				key = "items" // `items` is about those after them
			}
			if key != "type" {
				about = append(about, key)
			}
		}
		if slices.ContainsFunc(about, func(key string) bool { return said[key] }) {
			others = append(others, part)
			continue
		}
		if part["type"] == "number" && one["type"] == "integer" {
			part["type"] = "integer"
		}
		maps.Copy(one, part)
		for _, key := range about {
			said[key] = true
		}
	}
	if len(others) > 0 {
		one["allOf"] = others
	}
	return one
}

func asJSON(expr ast.Expr) (map[string]any, error) {
	data, err := cuecontext.New().BuildExpr(expr).MarshalJSON()
	if err != nil {
		return nil, err
	}
	var value map[string]any
	return value, decodeExact(data, &value)
}

// durationText is a duration in the one unit a #Duration has.
func durationText(d time.Duration) string {
	for _, unit := range []struct {
		is   time.Duration
		name string
	}{{time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}} {
		if d%unit.is == 0 {
			return fmt.Sprintf("%d%s", d/unit.is, unit.name)
		}
	}
	return fmt.Sprintf("%dms", d.Milliseconds())
}
