package main

import (
	"cmp"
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
	"cuelang.org/go/cue/token"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/spec"
)

// commandDefinition is what a plugin defines for a command word (D-CLI-8). One of a plugin that parses its words
// itself has no rows: its definition is a list `args`, and it gets every word of the call in it (D-PLUG-9).
type commandDefinition struct {
	Word    string // as it is typed
	Summary string
	Rows    []commandRow
	Open    commandRow // the call of one without rows: its words as a list
}

// commandRow is one command: the word itself, or a subcommand of it.
type commandRow struct {
	Path        []string // the words typed after the command word; none for a word that is one command
	Text        string
	Deadline    time.Duration
	Mutates     bool
	Interactive bool // it takes each key of its terminal (D-PROTO-26)
	Argument    cue.Value
	Schema      spec.Opaque       // the JSON Schema of Argument
	Fields      []commandArgument // in the order of the definition
	Place       []string
	Rest        string
}

// commandArgument is an argument of a command.
type commandArgument struct {
	Name     string
	Text     string
	Type     cue.Value
	Default  cue.Value // what it is when it is not typed, if its definition says so
	List     bool
	Required bool
	Always   bool // the call has it whether or not it is typed
}

// option is the argument as an option of the command line.
func (a commandArgument) option() string { return "--" + typedName(a.Name) }

// flag says whether the argument is a bool, which is typed as an option without a value.
func (a commandArgument) flag() bool { return cueKind(a.Type) == cue.BoolKind }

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
		return commandDefinition{}, fmt.Errorf("command %q: plugin %s: its schema: %w", typedName(word), p.Key, err)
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
		return fail(err)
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
	if args, ok := fields["args"]; ok && cueKind(args) == cue.ListKind {
		all := commandArgument{Name: "args", Text: comment(args), Type: args, List: true, Required: true}
		def.Open = commandRow{Deadline: openDeadline, Fields: []commandArgument{all}, Rest: all.Name,
			Argument: row.LookupPath(cue.MakePath(cue.Str("argument").Required())).FillPath(cue.MakePath(cue.Str(all.Name)), args)}
		if written, ok := fields["deadline"]; ok {
			if def.Open.Deadline, err = deadlineOf(written); err != nil {
				return def, err
			}
		}
		def.Open.Schema, err = def.Open.jsonSchema() // it has none where the type refers to a field beside `args` without a value
		return def, err
	}
	deadline, single := fields["deadline"]
	single = single && cueKind(deadline) == cue.StringKind // a subcommand may have that name
	form, name := table, "#CommandTable"
	if single {
		form, name = row, "#CommandRow"
	}
	if err := v.Unify(form).Validate(); err != nil {
		return def, fmt.Errorf("its definition is no %s: %w", name, err)
	}
	// The word a `rest` can be is the name of an argument, in both forms.
	argumentName := row.LookupPath(cue.MakePath(cue.Str("rest").Optional()))
	var errs []error
	if def.Summary == "" {
		errs = append(errs, errors.New("its definition has no doc comment"))
	}
	if single {
		r, err := commandRowOf(v, argumentName, nil, def.Summary)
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
		r, err := commandRowOf(it.Value(), argumentName, strings.Fields(path), text)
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

func commandRowOf(v, argumentName cue.Value, path []string, text string) (commandRow, error) {
	row := commandRow{Path: path, Text: text, Argument: v.LookupPath(cue.ParsePath("argument"))}
	for name, to := range map[string]any{"place": &row.Place, "rest": &row.Rest, "mutates": &row.Mutates, "interactive": &row.Interactive} {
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
	if row.Argument.Allows(cue.AnyString) {
		return row, errors.New("its `argument` is not one closed struct: `close({…})` closes one")
	}
	it, err := row.Argument.Fields(cue.Optional(true))
	if err != nil {
		return row, err
	}
	for it.Next() {
		a := commandArgumentOf(it.Selector(), it.Value())
		if !allows(argumentName, asCUE(a.Name)) {
			return row, fmt.Errorf("the argument %q has a name that is none: %v", a.Name, argumentName)
		}
		row.Fields = append(row.Fields, a)
	}
	filled, err := row.values(nil) // a default can meet a condition as well; what else is wrong with that call is no matter here
	if conditional := conditionalArgument(""); errors.As(err, &conditional) {
		return row, conditional
	}
	for _, values := range append(row.boolTrials(), filled) {
		fields, err := row.fieldsBeside(values)
		if err != nil {
			continue // the definition may forbid them
		}
		if err := row.unconditional(fields); err != nil {
			return row, err
		}
	}
	if err := row.check(); err != nil {
		return row, err
	}
	row.Schema, err = row.jsonSchema()
	return row, err
}

// boolTrials are values the bools of a row can have: none of them typed, each alone, and all. They show a condition on
// a bool without a command line.
func (r commandRow) boolTrials() []map[string]any {
	none, all := map[string]any{}, map[string]any{}
	for _, a := range r.Fields {
		if a.flag() {
			none[a.Name], all[a.Name] = false, true
		}
	}
	trials := append(make([]map[string]any, 0, 2+len(none)), none, all)
	for name := range none {
		one := maps.Clone(none)
		one[name] = true
		trials = append(trials, one)
	}
	return trials
}

func deadlineOf(v cue.Value) (time.Duration, error) {
	if _, marked := v.Default(); marked {
		return 0, errors.New("its `deadline` has a default")
	}
	written, err := v.String()
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(written)
	if err == nil && (d <= 0 || d%time.Millisecond != 0) { // a list `args` may write it in a form that #Duration does not have
		return 0, fmt.Errorf("its `deadline` is %s, and has to be whole milliseconds above zero", written)
	}
	return d, err
}

func commandArgumentOf(name cue.Selector, v cue.Value) commandArgument {
	a := commandArgument{Name: name.Unquoted(), Text: comment(v), Type: v, List: cueKind(v) == cue.ListKind, Default: writtenDefault(v)}
	required := name.ConstraintType() == cue.RequiredConstraint
	a.Always = !required && name.ConstraintType() != cue.OptionalConstraint
	a.Required = required || !a.flag() && a.Always && !complete(v) && !hasMark(v)
	return a
}

// complete says whether a value is one without a word of the command line.
func complete(v cue.Value) bool { return v.Validate(cue.Concrete(true), cue.Final()) == nil }

// cueKind is the kind of a value, also where CUE knows none yet: for a list, a rule that does not let it be empty, which
// it is until it is typed; for any other, a rule that asks for an argument that is not typed.
func cueKind(v cue.Value) cue.Kind { return kindOfParts(v, cue.Value.IncompleteKind) }

// elementKind is the kind of what a list can have any number of.
func elementKind(v cue.Value) cue.Kind {
	return kindOfParts(v, func(v cue.Value) cue.Kind {
		if each := v.LookupPath(cue.MakePath(cue.AnyIndex)); each.Exists() {
			return cueKind(each)
		}
		return cue.BottomKind
	})
}

// kindOfParts is the kind of a value, or where it has none that of the values it is put together from.
func kindOfParts(v cue.Value, of func(cue.Value) cue.Kind) cue.Kind {
	if kind := of(v); kind != cue.BottomKind {
		return kind
	}
	op, parts := cue.Dereference(v).Expr()
	kind := cue.BottomKind
	if op != cue.AndOp && op != cue.OrOp {
		return kind
	}
	for _, part := range parts {
		switch each := kindOfParts(part, of); {
		case op == cue.OrOp || kind == cue.BottomKind:
			kind |= each
		case each != cue.BottomKind:
			kind &= each
		}
	}
	return kind
}

// writtenDefault is what the definition says a value is when it is not typed. A value that can be nothing else is no
// default, nor is what CUE says of an open list, that it ends where its fixed elements do.
func writtenDefault(v cue.Value) cue.Value {
	byDefault, _ := v.Default()
	if !complete(byDefault) || byDefault.Subsume(v, cue.Raw()) == nil || v.LookupPath(cue.MakePath(cue.AnyIndex)).Exists() {
		return cue.Value{}
	}
	return byDefault
}

// hasMark says whether the definition of a value marks a default, whatever that is.
func hasMark(v cue.Value) bool {
	marked := false
	if source := v.Source(); source != nil {
		ast.Walk(source, func(n ast.Node) bool {
			unary, ok := n.(*ast.UnaryExpr)
			marked = marked || ok && unary.Op == token.MUL
			_, list := n.(*ast.ListLit) // a mark in it is one of its elements
			return !list
		}, nil)
	}
	return marked
}

// typedKinds are the kinds of a value that a word of the command line can be.
const typedKinds = cue.StringKind | cue.NumberKind

// wrong says why no word of the command line gives the argument every value it can have, or nothing.
func (a commandArgument) wrong() string {
	kind := cueKind(a.Type)
	if a.List {
		kind = cmp.Or(elementKind(a.Type), cue.StringKind)
	}
	switch {
	case kind == cue.BottomKind:
		if err := a.Type.Validate(); err != nil {
			return "has no type: " + saidByCUE(err)[0].Text
		}
		return "has no type until something else is typed"
	case !a.flag() && kind&typedKinds == 0:
		return fmt.Sprintf("is a %v, which no word can be", kind)
	case !a.flag() && kind&cue.BoolKind != 0:
		return "is a bool or something else, and an option without a value is a bool alone"
	case a.flag() && a.Required:
		return "is a bool that has to be typed, and a bool is false until it is typed"
	case a.flag() && (!allows(a.Type, asCUE(true)) || !allows(a.Type, asCUE(false))):
		return "is a bool that is always the same"
	case a.flag() && a.Default.Exists() && fmt.Sprint(a.Default) == "true":
		return "is true by default, and a bool is false until it is typed"
	case a.Required && hasMark(a.Type):
		return "has a default, and has to be typed"
	case a.List:
		return a.wrongElement()
	}
	return ""
}

// wrongElement says which of the elements a list always has is none that a word can be, or nothing.
func (a commandArgument) wrongElement() string {
	for _, form := range listForms(a.Type) {
		it, err := form.List()
		for err == nil && it.Next() {
			kind := cueKind(it.Value())
			if kind != cue.BottomKind && (kind&typedKinds == 0 || kind&cue.BoolKind != 0) { // one of no kind yet waits for another argument
				return fmt.Sprintf("has the element %v, a %v, which no word can be", it.Selector(), kind)
			}
		}
	}
	return ""
}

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
		if wrong := a.wrong(); wrong != "" {
			fail(a.Name, "%s", wrong)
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
		if i == 0 && r.Mutates && a.List && len(referenceKinds([]cue.Value{a.Type})) > 0 {
			fail(name, "of `place` is a list of references, and a mutating command locks the one deployment its first argument in `place` names as a reference (D-DEP-4)")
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
