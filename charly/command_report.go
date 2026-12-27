package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
		report := row.report()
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

func (r commandRow) report() spec.CommandReport {
	place := make([]spec.ArgumentName, len(r.Place))
	for i, name := range r.Place {
		place[i] = spec.ArgumentName(name)
	}
	return spec.CommandReport{
		Path: spec.CommandPath(strings.Join(r.Path, " ")), Description: spec.Text(r.Text), Argument: r.Schema,
		Place: place, Rest: spec.ArgumentName(r.Rest), Deadline: durationText(r.Deadline), Mutates: r.Mutates,
	}
}

// jsonSchema is the JSON Schema of the arguments, with the doc comment and the default of each (D-PROTO-25). CUE's
// generator has the type of each, and a default is what core gives the argument in a call that has none. Where arguments
// depend on each other the generator would take the defaults for the values, so there the schema leaves to core what each
// takes and whether it has to be given.
func (r commandRow) jsonSchema() (spec.Opaque, error) {
	dependent := r.dependent()
	values, refused := r.values(nil) // a definition can refuse a call that has no argument: then no argument has a default
	bare := r.Argument.Unify(asCUE(values))
	var types []cue.Value
	from := make([]int, len(r.Fields)+1) // where the parts of each argument begin
	for i, a := range r.Fields {
		switch {
		case dependent:
		case a.List:
			types = append(types, partsOf(a.Type)...)
		default:
			types = append(types, a.Type)
		}
		from[i+1] = len(types)
	}
	exprs, shared, err := jsonschema.GenerateMany(types, "#/$defs", &jsonschema.GenerateConfig{DescriptionFunc: func(cue.Value) string { return "" }})
	if err != nil {
		return nil, err
	}
	properties, required := map[string]any{}, []string{}
	for i, a := range r.Fields {
		parts := make([]map[string]any, from[i+1]-from[i])
		for n := range parts {
			says, err := asJSON(exprs[from[i]+n])
			if err != nil {
				return nil, err
			}
			parts[n], _ = says.(map[string]any) // else it is `true`: JSON Schema has no word for the rule
		}
		property := allOf(parts)
		if dependent {
			property = map[string]any{"$comment": "What this argument takes can depend on the others, and charly checks it. A default is that of a call with no argument."}
		}
		if a.Text != "" { // only a list `args` may be without one
			property["description"] = a.Text
		}
		_, filled := values[a.Name] // a list `args` that has to be given is complete without that, being empty
		if value := bare.LookupPath(cue.MakePath(cue.Str(a.Name))); refused == nil && (filled || !a.Required) && complete(value) {
			property["default"] = value
		}
		if a.Required && !filled && !dependent {
			required = append(required, a.Name)
		}
		properties[a.Name] = property
	}
	schema := spec.Opaque{"$schema": jsonschema.VersionDraft2020_12.String(), "type": "object", "properties": properties,
		"$comment": "Charly checks the arguments by the definition of the command, which can have a rule that JSON Schema has no word for.",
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
	data, err := json.Marshal(schema)
	if err = errors.Join(err, json.Unmarshal(data, &map[string]any{})); err != nil { // a plugin reads it so, and then a number can be too large for Go
		return nil, fmt.Errorf("the JSON Schema of its arguments: %w", err)
	}
	return schema, nil
}

// partsOf are the types that a list has to be at once. The generator takes each alone, because it cannot take a list
// with a rule that the empty list breaks.
func partsOf(list cue.Value) []cue.Value {
	op, all := cue.Dereference(list).Expr()
	if op != cue.AndOp {
		return []cue.Value{list}
	}
	var parts []cue.Value
	for _, part := range all {
		parts = append(parts, partsOf(part)...)
	}
	return parts
}

// dependent says whether an argument of the row may refer to another one: in its type, in a condition or in a field between
// the two. The exported definition has such a reference by the name of the argument, by an alias or by `self`. Two more
// count, because they can hide one: a condition or a `for`, and a name in quotes, which is how the export writes a name
// that it has computed.
func (r commandRow) dependent() bool {
	found, names := false, map[ast.Node]bool{} // a name that defines or selects a field refers to none
	ast.Walk(r.Argument.Syntax(cue.InlineImports(true)), func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.PostfixAlias:
			found = true
		case *ast.Comprehension:
			found = true
		case *ast.Field:
			_, computed := n.Label.(*ast.BasicLit)
			found = found || computed
			names[n.Label] = true
		case *ast.SelectorExpr:
			names[n.Sel] = true
		case *ast.Ident:
			_, argument := r.argument(n.Name)
			found = found || !names[n] && (argument || n.Name == "self")
		}
		return !found
	}, nil)
	return found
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

func asJSON(expr ast.Expr) (any, error) {
	data, err := cuecontext.New().BuildExpr(expr).MarshalJSON()
	if err != nil {
		return nil, err
	}
	var value any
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
