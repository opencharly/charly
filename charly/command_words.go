package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	cueerrors "cuelang.org/go/cue/errors"
	"github.com/opencharly/spec/spec"
)

// commandCall is what the words after a command word say.
type commandCall struct {
	Row    *commandRow
	Config spec.Opaque // the arguments by name, defaults included; under the words of the row for a subcommand
	Format string      // the form `--format` asks for, or none
	Help   string      // what `--help` prints, or none
}

// formatOption is the one option of charly itself that may stand after the command word too.
const formatOption = "--format"

// read reads the words typed after the command word by its definition (D-CLI-8).
func (d commandDefinition) read(words []string) (commandCall, error) {
	row := d.row(words)
	if row == nil {
		if at := slices.IndexFunc(words, asksForHelp); at >= 0 || len(words) == 0 {
			return commandCall{Help: d.help(words[:max(at, 0)])}, nil
		}
		if strings.HasPrefix(words[0], "-") {
			return commandCall{}, fmt.Errorf("its subcommand is typed first, before %s", words[0])
		}
		return commandCall{}, fmt.Errorf("it has no subcommand %q", strings.Join(words, " "))
	}
	r := commandReader{row: row, place: row.Place, typed: map[string]any{}}
	words = words[len(row.Path):]
	for len(words) > 0 && !r.help {
		var err error
		if words, err = r.next(words); err != nil {
			return commandCall{}, err
		}
	}
	if r.help {
		return commandCall{Help: d.help(row.Path)}, nil
	}
	config, err := r.config()
	if err != nil {
		return commandCall{}, err
	}
	return commandCall{Row: row, Config: row.named(config), Format: r.format}, nil
}

// named is the arguments of the row as its plugin gets them: under the words of a subcommand.
func (r commandRow) named(config spec.Opaque) spec.Opaque {
	if len(r.Path) == 0 {
		return config
	}
	return spec.Opaque{strings.Join(r.Path, " "): config}
}

// started is the call that a plugin asks for with the arguments by name, checked as one that is typed (D-PROTO-25).
func (d commandDefinition) started(config spec.Opaque) (commandCall, error) {
	calls := d.calls()
	row, arguments := &calls[0], map[string]any(config)
	if len(row.Path) > 0 {
		names := slices.Sorted(maps.Keys(config))
		i := slices.IndexFunc(calls, func(r commandRow) bool { return len(names) == 1 && strings.Join(r.Path, " ") == names[0] })
		if i < 0 {
			return commandCall{}, fmt.Errorf("its `config` has one field, named after a subcommand, not %q", names)
		}
		given, ok := config[names[0]].(map[string]any)
		if !ok {
			return commandCall{}, fmt.Errorf("the arguments of its subcommand %q are no struct", names[0])
		}
		row, arguments = &calls[i], given
	}
	sent := map[string]givenValue{}
	for _, name := range slices.Sorted(maps.Keys(arguments)) {
		if _, ok := row.argument(name); !ok {
			return commandCall{}, fmt.Errorf("it has no argument %s", name)
		}
		sent[name] = sentValue(arguments[name])
	}
	filled, err := row.filled(sent)
	if err != nil {
		return commandCall{}, err
	}
	return commandCall{Row: row, Config: row.named(filled)}, nil
}

// row is the command the first words name: the one with the most of them.
func (d commandDefinition) row(words []string) *commandRow {
	var found *commandRow
	for i, r := range d.Rows {
		if len(r.Path) <= len(words) && slices.Equal(r.Path, words[:len(r.Path)]) && (found == nil || len(r.Path) > len(found.Path)) {
			found = &d.Rows[i]
		}
	}
	return found
}

func asksForHelp(word string) bool { return word == "--help" || word == "-h" }

// commandReader reads the words of one command.
type commandReader struct {
	row    *commandRow
	place  []string // the arguments that are still to be typed by place
	typed  map[string]any
	format string
	help   bool
}

// next reads the first of the words, with its value if it is an option that has one, and returns those after it.
func (r *commandReader) next(words []string) ([]string, error) {
	word, words := words[0], words[1:]
	if strings.HasPrefix(word, "-") {
		return r.option(word, words)
	}
	if len(r.place) == 0 {
		if r.row.Rest == "" {
			return nil, fmt.Errorf("%q is one word too many", word)
		}
		rest, _ := r.row.argument(r.row.Rest)
		for _, word := range append([]string{word}, words...) {
			if err := r.set(rest, rest.Name, word); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	a, _ := r.row.argument(r.place[0])
	if !a.List {
		r.place = r.place[1:]
	}
	return words, r.set(a, a.Name, word)
}

func (r *commandReader) option(word string, words []string) ([]string, error) {
	if asksForHelp(word) {
		r.help = true
		return words, nil
	}
	name, value, given := strings.Cut(word, "=")
	i := slices.IndexFunc(r.row.Fields, func(a commandArgument) bool { return a.option() == name && r.row.asOption(a.Name) })
	if i < 0 && name != formatOption {
		return nil, fmt.Errorf("it has no option %s", name)
	}
	if i >= 0 && r.row.Fields[i].flag() {
		if given {
			return nil, fmt.Errorf("%s takes no value", name)
		}
		if _, twice := r.typed[r.row.Fields[i].Name]; twice {
			return nil, fmt.Errorf("%s is typed twice", name)
		}
		r.typed[r.row.Fields[i].Name] = true
		return words, nil
	}
	if !given {
		if len(words) == 0 {
			return nil, fmt.Errorf("%s needs a value", name)
		}
		if strings.HasPrefix(words[0], "-") {
			return nil, fmt.Errorf("%s needs a value, and %s is an option: a value that starts with - is typed %s=%s", name, words[0], name, words[0])
		}
		value, words = words[0], words[1:]
	}
	if i < 0 {
		if !slices.Contains(outputFormats, value) {
			return nil, fmt.Errorf("%s: it is %s, not %q", name, strings.Join(outputFormats, " or "), value)
		}
		if r.format != "" {
			return nil, fmt.Errorf("%s is typed twice", name)
		}
		r.format = value
		return words, nil
	}
	return words, r.set(r.row.Fields[i], name, value)
}

// set keeps a word typed for an argument, which is one of several only for a list. What value it is depends on what else
// is typed.
func (r *commandReader) set(a commandArgument, typedAs, word string) error {
	words, twice := r.typed[a.Name].([]string)
	if twice && !a.List {
		return fmt.Errorf("%s is typed twice", typedAs)
	}
	r.typed[a.Name] = append(words, word)
	return nil
}

// givenValue is what somebody gave for an argument: for each of its elements, or for the one value it is, the forms it can
// be taken in, best first.
type givenValue struct {
	list  bool
	shown []string
	forms [][]any
}

// typedValue is what was typed for an argument. Each word is a text, or where the type has none a number, which stays as
// it is written, however long.
func (a commandArgument) typedValue(words []string) (givenValue, error) {
	v := givenValue{list: a.List}
	for _, word := range words {
		quoted := strconv.Quote(word)
		if !utf8.ValidString(word) {
			return v, fmt.Errorf("%s is not UTF-8", quoted)
		}
		v.shown = append(v.shown, quoted)
		v.forms = append(v.forms, []any{word, numberOr(word, ""), numberOr(word, ".0")}) // a float is no integer in CUE
	}
	return v, nil
}

// sentValue is what a request has for an argument. A client of the JSON Schema may write 3 for a float and 3.0 for an
// integer, which are one number to it.
func sentValue(value any) givenValue {
	elements, list := value.([]any)
	if !list {
		elements = []any{value}
	}
	v := givenValue{list: list}
	for _, element := range elements {
		shown, _ := json.Marshal(element) // it was read from JSON
		forms := []any{element}
		if n, ok := element.(json.Number); ok {
			forms = append(forms, otherNumber(n))
		}
		v.shown, v.forms = append(v.shown, string(shown)), append(v.forms, forms)
	}
	return v
}

// otherNumber is an integer as a float, and a float without a fraction as an integer.
func otherNumber(n json.Number) json.Number {
	if !strings.ContainsAny(n.String(), ".eE") {
		return n + ".0"
	}
	exact, ok := new(big.Rat).SetString(n.String()) // not ok beyond an exponent of a million
	if !ok || !exact.IsInt() {
		return n
	}
	return json.Number(exact.Num().String())
}

// value is what was given as a value of the argument's type.
func (a commandArgument) value(given givenValue) (any, error) {
	if given.list {
		return a.list(given)
	}
	value, ok := formOf(a.Type, given.forms[0])
	if !ok {
		return nil, fmt.Errorf("%s is not what it takes, %v", given.shown[0], a.Type)
	}
	return value, nil
}

// formOf is the form in which something is a value of a type: the first that settles it, or the first that may yet do so.
func formOf(v cue.Value, forms []any) (any, bool) {
	for _, fits := range []func(v, value cue.Value) bool{settles, allows} {
		for _, form := range forms {
			if fits(v, asCUE(form)) {
				return form, true
			}
		}
	}
	return nil, false
}

// list is what was given for a list. A shell writes every file of a directory for a `*`, so each element is read once, by
// the type of its place in the list.
func (a commandArgument) list(given givenValue) (any, error) {
	first := make([]any, len(given.forms))
	for i, forms := range given.forms {
		first[i] = forms[0]
	}
	if settles(a.Type, asCUE(first)) {
		return first, nil
	}
	unknown := cuecontext.New().CompileString("[" + strings.Repeat("_, ", len(first)) + "]")
	wrong := -1 // the element the most others come before
	forms := listForms(a.Type)
	for _, form := range forms {
		values := make([]any, 0, len(first))
		each, err := form.Unify(unknown).List()
		for err == nil && each.Next() {
			value, ok := formOf(each.Value(), given.forms[len(values)])
			if !ok {
				wrong = max(wrong, len(values))
				break
			}
			values = append(values, value)
		}
		if err == nil && len(values) == len(first) {
			return values, nil
		}
	}
	takes := make([]string, 0, len(forms))
	for _, form := range forms {
		if form.LookupPath(cue.MakePath(cue.AnyIndex)).Exists() || form.Validate() == nil { // else a rule forbids its length
			takes = append(takes, fmt.Sprint(form))
		}
	}
	if len(takes) == 0 { // no form of it can be shown alone
		takes = append(takes, fmt.Sprint(a.Type))
	}
	what := fmt.Sprintf("a list of these %d", len(first))
	if wrong >= 0 {
		what = given.shown[wrong]
	}
	return nil, fmt.Errorf("%s is not what it takes, %s", what, strings.Join(takes, " or "))
}

// listForms are the lists a type is one of.
func listForms(v cue.Value) []cue.Value {
	op, parts := cue.Dereference(v).Expr()
	var forms []cue.Value
	for _, part := range parts {
		switch {
		case op == cue.OrOp:
			forms = append(forms, listForms(part)...)
		case op == cue.AndOp && forms == nil:
			forms = listForms(part)
		case op == cue.AndOp:
			both := make([]cue.Value, 0, len(forms))
			for _, one := range forms {
				for _, other := range listForms(part) {
					both = append(both, one.Unify(other))
				}
			}
			forms = both
		}
	}
	if forms == nil {
		return []cue.Value{v}
	}
	return forms
}

// numberOr is the word as a number, with fraction behind it. An empty word stays one, for JSON would make it 0; any other
// that is no number then is no value of any type.
func numberOr(word, fraction string) any {
	if word == "" {
		return word
	}
	return json.Number(word + fraction)
}

// allows says whether something of a type can be the value.
func allows(v, value cue.Value) bool { return v.Unify(value).Validate() == nil }

// settles says whether something of a type is the value, whatever else is typed.
func settles(v, value cue.Value) bool { return v.Unify(value).Validate(cue.Concrete(true)) == nil }

// asCUE is a value of the command line in CUE. It goes by JSON, in which a number has all its digits.
func asCUE(value any) cue.Value {
	data, err := json.Marshal(value)
	ctx := cuecontext.New()
	if err != nil {
		return ctx.CompileString("_|_")
	}
	return ctx.CompileBytes(bytes.ReplaceAll(data, []byte("\ufeff"), []byte(`\ufeff`))) // CUE takes no such character in its text
}

// arguments are the arguments of the row, each as what it is beside the values of others.
func (r commandRow) arguments(values map[string]any) (map[string]commandArgument, error) {
	fields, err := r.fieldsBeside(values)
	if err != nil {
		return nil, r.inWords(err)
	}
	return fields, r.unconditional(fields)
}

func (r commandRow) fieldsBeside(values map[string]any) (map[string]commandArgument, error) {
	it, err := r.Argument.Unify(asCUE(values)).Fields(cue.Optional(true))
	if err != nil {
		return nil, err
	}
	fields := map[string]commandArgument{}
	for it.Next() {
		a := commandArgumentOf(it.Selector(), it.Value())
		fields[a.Name] = a
	}
	return fields, nil
}

// conditionalArgument is the name of an argument that only some values of others make, as an error.
type conditionalArgument string

func (a conditionalArgument) Error() string {
	return fmt.Sprintf("the argument %s stands only under a condition: it needs a field outside of it too", string(a))
}

// unconditional says which argument is there only beside some values of others. It is none a command line can have, for
// its words are read before their values are known.
func (r commandRow) unconditional(fields map[string]commandArgument) error {
	declared := map[string]commandArgument{}
	for _, a := range r.Fields {
		declared[a.Name] = a
	}
	for _, pair := range [][2]map[string]commandArgument{{declared, fields}, {fields, declared}} {
		for _, name := range slices.Sorted(maps.Keys(pair[0])) {
			if _, ok := pair[1][name]; !ok {
				return conditionalArgument(name)
			}
		}
	}
	return nil
}

// cueSays is one thing CUE says is wrong, and the path of the value it is about.
type cueSays struct {
	Path []string
	Text string
}

func saidByCUE(err error) []cueSays {
	all := cueerrors.Errors(err)
	says := make([]cueSays, 0, len(all))
	for _, each := range all {
		format, args := each.Msg()
		says = append(says, cueSays{each.Path(), fmt.Sprintf(format, args...)})
	}
	return says
}

// inWords is an error of CUE about the arguments, by the names they have on the command line.
func (r commandRow) inWords(err error) error {
	all := saidByCUE(err)
	errs := make([]error, 0, len(all))
	at := len(r.Argument.Path().Selectors())
	for _, says := range all {
		about := "what is typed does not go together"
		if len(says.Path) > at {
			if a, ok := r.argument(says.Path[at]); ok {
				about = r.nameOf(a)
			}
		}
		errs = append(errs, fmt.Errorf("%s: %s", about, says.Text))
	}
	return errors.Join(errs...)
}

// read reads the given arguments that are not read yet, each beside the values there are, and says whether it read any. Of
// the others, wrong says why they do not fit, and open is the values that what is still to come may yet refuse.
func (r commandRow) read(given map[string]givenValue, values map[string]any) (read bool, open map[string]any, wrong, err error) {
	open = map[string]any{}
	for _, a := range r.Fields {
		what, ok := given[a.Name]
		if _, there := values[a.Name]; there || !ok {
			continue
		}
		now, err := r.arguments(values)
		if err != nil {
			return false, nil, nil, err
		}
		value, err := now[a.Name].value(what)
		switch {
		case err != nil:
			wrong = errors.Join(wrong, fmt.Errorf("%s: %w", r.nameOf(a), err))
		case settles(now[a.Name].Type, asCUE(value)):
			maps.DeleteFunc(values, func(name string, _ any) bool { // a default filled in before may be another one now
				other, _ := r.argument(name)
				_, kept := given[name]
				return !other.flag() && !kept
			})
			values[a.Name], read = value, true
		default:
			open[a.Name] = value
		}
	}
	return read, open, wrong, nil
}

// config is every argument by its name.
func (r *commandReader) config() (spec.Opaque, error) {
	given := map[string]givenValue{}
	for _, a := range r.row.Fields {
		switch typed := r.typed[a.Name].(type) {
		case nil:
		case []string:
			value, err := a.typedValue(typed)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", r.row.nameOf(a), err)
			}
			given[a.Name] = value
		default:
			given[a.Name] = sentValue(true)
		}
	}
	return r.row.filled(given)
}

// values are the given arguments and the defaults of the others. One may depend on another in either.
func (r commandRow) values(given map[string]givenValue) (map[string]any, error) {
	values := map[string]any{}
	for _, a := range r.Fields {
		if !a.flag() {
			continue
		}
		values[a.Name] = false
		if what, ok := given[a.Name]; ok {
			value, err := a.value(what)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", r.nameOf(a), err)
			}
			values[a.Name] = value
		}
	}
	for again := true; again; {
		read, open, wrong, err := r.read(given, values)
		again = read
		if err == nil && !read {
			again, err = r.fill(given, values)
		}
		if err != nil {
			return nil, err
		}
		if !again {
			if wrong != nil {
				return nil, wrong
			}
			maps.Copy(values, open) // nothing else will come
		}
	}
	return values, nil
}

// filled is every argument by its name, when the definition has them all.
func (r commandRow) filled(given map[string]givenValue) (spec.Opaque, error) {
	values, err := r.values(given)
	if err != nil {
		return nil, err
	}
	if err := r.needs(values); err != nil {
		return nil, err
	}
	filled := r.Argument.Unify(asCUE(values))
	if err := filled.Validate(cue.Concrete(true), cue.Final()); err != nil {
		return nil, r.inWords(err)
	}
	data, err := filled.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var config spec.Opaque
	return config, decodeExact(data, &config)
}

// decodeExact reads a JSON value whose numbers keep every digit.
func decodeExact(data []byte, to any) error {
	exact := json.NewDecoder(bytes.NewReader(data))
	exact.UseNumber()
	return exact.Decode(to)
}

// fill gives the arguments that are not given their defaults, each beside those before it, and says whether there was one.
func (r commandRow) fill(given map[string]givenValue, values map[string]any) (filled bool, err error) {
	for _, a := range r.Fields {
		_, there := values[a.Name]
		if _, ok := given[a.Name]; there || ok {
			continue
		}
		now, err := r.arguments(values)
		if err != nil {
			return false, err
		}
		if now[a.Name].Default.Exists() {
			values[a.Name], filled = now[a.Name].Default, true
		}
	}
	return filled, nil
}

// needs says which arguments still have to be typed: those that are required, or else those whose default waits for one.
func (r commandRow) needs(values map[string]any) error {
	now, err := r.arguments(values)
	if err != nil {
		return err
	}
	var needed, open []string
	for _, a := range r.Fields {
		_, there := values[a.Name]
		switch is := now[a.Name]; {
		case there:
		case a.Required || is.Required:
			needed = append(needed, r.typedAs(a))
		case is.Always && !complete(is.Type):
			open = append(open, r.typedAs(a))
		}
	}
	if len(needed) == 0 {
		needed = open
	}
	if len(needed) == 0 {
		return nil
	}
	return fmt.Errorf("it needs %s", strings.Join(needed, " and "))
}

// nameOf is what an argument goes by on the command line.
func (r commandRow) nameOf(a commandArgument) string {
	if r.asOption(a.Name) {
		return a.option()
	}
	return a.Name
}

// typedAs is how an argument is written on the command line, in help and in errors.
func (r commandRow) typedAs(a commandArgument) string {
	switch {
	case a.flag():
		return a.option()
	case !r.asOption(a.Name) && a.List:
		return "<" + typedName(a.Name) + ">..."
	case !r.asOption(a.Name):
		return "<" + typedName(a.Name) + ">"
	}
	return a.option() + " <" + typedName(a.Name) + ">"
}

// help is the documentation of the commands that begin with the words of path, from the doc comments of their
// definitions (D-SCH-4).
func (d commandDefinition) help(path []string) string {
	var out strings.Builder
	line := func(row commandRow) string {
		words := append([]string{"charly", d.Word}, row.Path...)
		options := false
		for _, a := range row.Fields {
			if a.Required && row.asOption(a.Name) {
				words = append(words, row.typedAs(a))
				continue
			}
			options = options || row.asOption(a.Name)
		}
		if options {
			words = slices.Insert(words, 2+len(row.Path), "[options]")
		}
		for _, name := range append(slices.Clone(row.Place), row.Rest) {
			if a, ok := row.argument(name); ok && a.Required {
				words = append(words, row.typedAs(a))
			} else if ok {
				words = append(words, "["+row.typedAs(a)+"]")
			}
		}
		return strings.Join(words, " ")
	}
	var rows []commandRow
	for _, row := range d.Rows {
		if slices.Equal(row.Path, path) {
			rows = []commandRow{row}
			break
		}
		if len(row.Path) >= len(path) && slices.Equal(row.Path[:len(path)], path) {
			rows = append(rows, row)
		}
	}
	if len(rows) != 1 || len(path) == 0 && len(rows[0].Path) > 0 {
		if len(rows) == 0 {
			rows = d.Rows
		}
		fmt.Fprintf(&out, "charly %s — %s\n", d.Word, d.Summary)
		for _, row := range rows {
			fmt.Fprintf(&out, "\n%s\n%s", line(row), indented(row.Text))
		}
		return out.String()
	}
	fmt.Fprintf(&out, "%s\n%s", line(rows[0]), indented(rows[0].Text))
	for _, a := range rows[0].Fields {
		fmt.Fprintf(&out, "\n%s\n%s", rows[0].typedAs(a), indented(a.about()))
	}
	return out.String()
}

// about is the documentation of the argument, with its default.
func (a commandArgument) about() string {
	if a.Default.Exists() && !a.flag() {
		return fmt.Sprintf("%s\nIts default is %v.", a.Text, a.Default)
	}
	return a.Text
}

func indented(text string) string {
	return "  " + strings.ReplaceAll(text, "\n", "\n  ") + "\n"
}
