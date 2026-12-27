package main

import (
	"cmp"
	"context"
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
	var types []cue.Value
	from := make([]int, len(r.Fields)+1) // where the parts of each argument begin
	for i, a := range r.Fields {
		parts := []cue.Value{a.Type}
		if a.List {
			parts = partsOf(a.Type)
		}
		for _, part := range parts {
			if refersToArgument(part) { // of what a type refers to, JSON Schema has the definitions alone
				part = part.Eval()
			}
			types = append(types, part)
		}
		from[i+1] = len(types)
	}
	exprs, shared, err := jsonschema.GenerateMany(types, "#/$defs", &jsonschema.GenerateConfig{DescriptionFunc: func(cue.Value) string { return "" }})
	if err != nil {
		return nil, err
	}
	bare, err := r.values(nil)
	if err != nil {
		return nil, err
	}
	properties, required := map[string]any{}, []string{}
	for i, a := range r.Fields {
		parts := make([]map[string]any, from[i+1]-from[i])
		for n := range parts {
			at := from[i] + n
			if parts[n], err = asJSON(exprs[at]); err != nil {
				return nil, err
			}
			if len(parts[n]) == 0 {
				parts[n]["$comment"] = fmt.Sprintf("JSON Schema has no word for %v, which holds too.", types[at])
			}
		}
		property := allOf(parts)
		if a.Type.IncompleteKind() == cue.StringKind { // the generator leaves it out where only a rule says so
			property["type"] = "string"
		}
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

// refersToArgument says whether a type is made of that of another argument, such as one whose default is the other.
func refersToArgument(v cue.Value) bool {
	if _, path := v.ReferencePath(); len(path.Selectors()) > 0 {
		return !path.Selectors()[len(path.Selectors())-1].IsDefinition()
	}
	op, parts := v.Expr()
	return (op == cue.OrOp || op == cue.AndOp) && slices.ContainsFunc(parts, refersToArgument)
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
