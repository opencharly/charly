package main

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/opencharly/spec/schemacompose"
)

// commandDefinition is what a plugin defines for a command word (D-CLI-8). One of a plugin that parses its words
// itself has no rows: its definition is a list `args`, and the call it gets does not change (D-PLUG-9).
type commandDefinition struct {
	Word    string // as it is typed
	Summary string
	Rows    []commandRow
	Open    time.Duration // how long a command without rows may take
}

// commandRow is one command: the word itself, or a subcommand of it.
type commandRow struct {
	Path     []string // the words typed after the command word; none for a word that is one command
	Text     string
	Deadline time.Duration
	Argument cue.Value
	Fields   []commandArgument // in the order of the definition
	Place    []string
	Rest     string
}

// commandArgument is an argument of a command.
type commandArgument struct {
	Name     string
	Text     string
	Type     cue.Value // of one word: for a list, of its elements
	List     bool
	Required bool
}

// option is the argument as an option of the command line.
func (a commandArgument) option() string { return "--" + typedName(a.Name) }

// flag says whether the argument is a bool, which is typed as an option without a value.
func (a commandArgument) flag() bool { return !a.List && a.Type.IncompleteKind() == cue.BoolKind }

func (r commandRow) argument(name string) (commandArgument, bool) {
	i := slices.IndexFunc(r.Fields, func(a commandArgument) bool { return a.Name == name })
	if i < 0 {
		return commandArgument{}, false
	}
	return r.Fields[i], true
}

// asOption says whether an argument is typed as an option.
func (r commandRow) asOption(name string) bool {
	return name != r.Rest && !slices.Contains(r.Place, name)
}

// commandForms are the two forms of a definition, for a schema that is read without core's part (D-SCH-12).
const commandForms = "import \"github.com/opencharly/spec/schema\"\n\nrow: schema.#CommandRow\ntable: schema.#CommandTable\n"

// definedCommand is the definition of the command word, read from the module of its plugin alone: a command runs in a
// project that does not load too.
func definedCommand(p servingPlugin, word string) (commandDefinition, error) {
	fail := func(err error) (commandDefinition, error) {
		return commandDefinition{}, fmt.Errorf("plugin %s: its schema: %w", p.Key, err)
	}
	tree, _, _, err := wordPlugin{Tree: p.Tree}.moduleOf()
	if err != nil {
		return fail(err)
	}
	ctx := cuecontext.New()
	schema, err := schemacompose.ServedSchema(ctx, tree, moduleSchemaDir)
	if err != nil {
		return fail(err)
	}
	forms, err := schemacompose.ServedText(ctx, commandForms)
	if err != nil {
		return commandDefinition{}, err
	}
	name := definitionOf(word[strings.LastIndexByte(word, '.')+1:], "Subcommand")
	defined := schema.LookupPath(cue.ParsePath(name))
	if !defined.Exists() {
		return fail(fmt.Errorf("it does not define %s", name))
	}
	def, err := commandDefinitionOf(word, defined, forms.LookupPath(cue.ParsePath("row")), forms.LookupPath(cue.ParsePath("table")))
	if err != nil {
		return def, fmt.Errorf("command %q: %w", typedName(word), err)
	}
	return def, nil
}

// commandDefinitions reads every definition of a composed document schema, by its word, and says which break a
// rule of D-CLI-8.
func commandDefinitions(schema cue.Value, pkg string) (map[string]commandDefinition, error) {
	table := func(name string) cue.Value { return schema.LookupPath(cue.MakePath(cue.Hid(name, pkg))) }
	defined, err := declaredFields(table("_command"))
	if err != nil {
		return nil, err
	}
	out := map[string]commandDefinition{}
	var errs []error
	for _, word := range slices.Sorted(maps.Keys(defined)) {
		def, err := commandDefinitionOf(word, cue.Dereference(defined[word]), table("_commandRow"), table("_commandTable"))
		if err != nil {
			errs = append(errs, fmt.Errorf("command %q: %w", typedName(word), err))
		}
		out[word] = def
	}
	return out, errors.Join(errs...)
}

func commandDefinitionOf(word string, v, row, table cue.Value) (commandDefinition, error) {
	def := commandDefinition{Word: typedName(word), Summary: comment(v)}
	fields, err := declaredFields(v)
	if err != nil {
		return def, err
	}
	if args, ok := fields["args"]; ok && args.IncompleteKind() == cue.ListKind {
		def.Open = openDeadline
		if written, ok := fields["deadline"]; ok {
			def.Open, err = deadlineOf(written)
		}
		return def, err
	}
	_, single := fields["deadline"]
	form, name := table, "#CommandTable"
	if single {
		form, name = row, "#CommandRow"
	}
	if err := v.Unify(form).Validate(); err != nil {
		return def, fmt.Errorf("its definition is no %s: %w", name, err)
	}
	var errs []error
	if def.Summary == "" {
		errs = append(errs, errors.New("its definition has no doc comment"))
	}
	if single {
		r, err := commandRowOf(v, nil, def.Summary)
		def.Rows = []commandRow{r}
		return def, errors.Join(append(errs, err)...)
	}
	it, err := v.Fields()
	if err != nil {
		return def, err
	}
	for it.Next() {
		path, text := it.Selector().Unquoted(), comment(it.Value())
		if text == "" {
			errs = append(errs, fmt.Errorf("%s: it has no doc comment", path))
		}
		r, err := commandRowOf(it.Value(), strings.Fields(path), text)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		}
		def.Rows = append(def.Rows, r)
	}
	if len(def.Rows) == 0 && len(errs) == 0 {
		errs = append(errs, errors.New("it has no subcommand"))
	}
	return def, errors.Join(errs...)
}

// comment is the text of the doc comments of a value.
func comment(v cue.Value) string {
	out := make([]string, 0, 1)
	for _, group := range v.Doc() {
		out = append(out, strings.TrimSpace(group.Text()))
	}
	return strings.Join(out, "\n")
}

func commandRowOf(v cue.Value, path []string, text string) (commandRow, error) {
	row := commandRow{Path: path, Text: text, Argument: v.LookupPath(cue.ParsePath("argument"))}
	for name, to := range map[string]any{"place": &row.Place, "rest": &row.Rest} {
		if field := v.LookupPath(cue.ParsePath(name)); field.Exists() {
			if err := field.Decode(to); err != nil {
				return row, err
			}
		}
	}
	var err error
	if row.Deadline, err = deadlineOf(v.LookupPath(cue.ParsePath("deadline"))); err != nil {
		return row, err
	}
	if !row.Argument.Exists() {
		return row, errors.New("it has no `argument`")
	}
	it, err := row.Argument.Fields(cue.Optional(true))
	if err != nil {
		return row, err
	}
	for it.Next() {
		row.Fields = append(row.Fields, commandArgumentOf(it.Selector(), it.Value()))
	}
	return row, row.check()
}

func deadlineOf(v cue.Value) (time.Duration, error) {
	written, err := v.String()
	if err != nil {
		return 0, err
	}
	return time.ParseDuration(written)
}

func commandArgumentOf(name cue.Selector, v cue.Value) commandArgument {
	a := commandArgument{Name: name.Unquoted(), Text: comment(v), Type: v, List: v.IncompleteKind() == cue.ListKind}
	if a.List {
		a.Type = v.LookupPath(cue.MakePath(cue.AnyIndex))
	}
	_, defaulted := v.Default()
	a.Required = !a.flag() && (name.ConstraintType() == cue.RequiredConstraint ||
		name.ConstraintType() != cue.OptionalConstraint && !defaulted && !v.IsConcrete())
	return a
}

// typedKinds are the kinds of a value that a word of the command line can be.
const typedKinds = cue.StringKind | cue.NumberKind

// check says which rules of D-CLI-8 the row breaks.
func (r commandRow) check() error {
	var errs []error
	fail := func(argument, format string, a ...any) {
		errs = append(errs, fmt.Errorf("the argument %s "+format, append([]any{argument}, a...)...))
	}
	for _, a := range r.Fields {
		if a.Text == "" {
			fail(a.Name, "has no doc comment")
		}
		if !a.flag() && a.Type.IncompleteKind()&typedKinds == 0 {
			fail(a.Name, "is a %v, which no word can be", a.Type.IncompleteKind())
		}
		if r.asOption(a.Name) && slices.Contains(coreOptionNames, a.option()) {
			fail(a.Name, "is the option %s, and charly itself has one of that name", a.option())
		}
	}
	optional := ""
	for i, name := range r.Place {
		a, ok := r.argument(name)
		switch {
		case !ok:
			fail(name, "of `place` is not defined")
		case a.flag():
			fail(name, "of `place` is a bool, which only an option can be")
		case a.List && (i < len(r.Place)-1 || r.Rest != ""):
			fail(name, "of `place` is a list, and not the last one typed")
		case a.Required && optional != "":
			fail(name, "of `place` is required, and stands after %s, which is not", optional)
		case !a.Required:
			optional = name
		}
	}
	if r.Rest != "" {
		switch a, ok := r.argument(r.Rest); {
		case !ok:
			fail(r.Rest, "of `rest` is not defined")
		case !a.List:
			fail(r.Rest, "of `rest` is no list")
		case slices.Contains(r.Place, r.Rest):
			fail(r.Rest, "stands in `place` and in `rest`")
		}
	}
	return errors.Join(errs...)
}

// coreOptionNames are the options charly itself has, as they are typed.
var coreOptionNames = func() []string {
	fields := reflect.VisibleFields(reflect.TypeFor[coreOptions]())
	names := append(make([]string, 0, 1+len(fields)), "--help")
	for _, field := range fields {
		names = append(names, "--"+field.Tag.Get("name"))
	}
	return names
}()
