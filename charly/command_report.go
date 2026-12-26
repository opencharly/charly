package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"cuelang.org/go/cue"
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
	reports, err := commandReports(ctx, project.commands())
	if err != nil && ctx.Err() == nil {
		return nil, callerror.Errorf("unmet", "command: %s", err)
	}
	return reports, err
}

// commandReports is an entry for each command, ordered by namespace, word and path. One that cannot be read is an error
// and not a gap that nobody sees.
func commandReports(ctx context.Context, served map[string]commandServing) ([]spec.CommandReport, error) {
	reports := []spec.CommandReport{}
	var errs []error
	for _, word := range slices.Sorted(maps.Keys(served)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := served[word].Err; err != nil {
			errs = append(errs, fmt.Errorf("%q %w", typedName(word), err))
			continue
		}
		definition, err := definedCommand(served[word].Plugin, word)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, row := range definition.calls() {
			report, err := row.report()
			if err != nil {
				errs = append(errs, fmt.Errorf("%q: %w", typedName(strings.Join(append([]string{word}, row.Path...), " ")), err))
				continue
			}
			namespace, name := "", word
			if before, after, ok := strings.Cut(word, "."); ok {
				namespace, name = before, after
			}
			report.Namespace, report.Word, report.Summary = spec.Name(namespace), spec.KeyWord(name), spec.Text(definition.Summary)
			reports = append(reports, report)
		}
	}
	slices.SortStableFunc(reports, func(a, b spec.CommandReport) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Word, b.Word), cmp.Compare(a.Path, b.Path))
	})
	return reports, errors.Join(errs...)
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
		Place: place, Rest: spec.ArgumentName(r.Rest), Deadline: r.Deadline.String(), Mutates: r.Mutates,
	}, err
}

// jsonSchema is the JSON Schema of the arguments, with the doc comment and the default of each (D-PROTO-25). CUE writes
// neither the comment of an argument that refers to a definition nor any default.
func (r commandRow) jsonSchema() (spec.Opaque, error) {
	expr, err := jsonschema.Generate(r.Argument, &jsonschema.GenerateConfig{DescriptionFunc: func(cue.Value) string { return "" }})
	if err != nil {
		return nil, err
	}
	data, err := cuecontext.New().BuildExpr(expr).MarshalJSON()
	if err != nil {
		return nil, err
	}
	var schema spec.Opaque
	if err := decodeExact(data, &schema); err != nil {
		return nil, err
	}
	schema["additionalProperties"] = false // core refuses an argument the definition does not have
	properties, _ := schema["properties"].(map[string]any)
	for _, a := range r.Fields {
		property, ok := properties[a.Name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("the argument %s is not in its JSON Schema", a.Name)
		}
		property["description"] = a.Text
		if a.flag() {
			property["default"] = false
		} else if a.Default.Exists() {
			property["default"] = a.Default
		}
	}
	return schema, nil
}
