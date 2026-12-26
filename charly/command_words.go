package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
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

// writtenNumber is a number as CUE and JSON both write one.
var writtenNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][-+]?[0-9]+)?$`)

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
	double, err := n.Float64()
	exact, ok := new(big.Rat).SetString(n.String())
	if err != nil || math.Abs(double) < 1 && double != 0 || !ok || !exact.IsInt() {
		return n
	}
	return json.Number(exact.Num().String())
}

// value is what was given as a value of the argument's type.
func (a commandArgument) value(given givenValue) (any, error) {
	if given.list {
		first := make([]any, len(given.forms))
		for i, forms := range given.forms {
			first[i] = forms[0]
		}
		if a.allows(asCUE(first)) { // in one step, for a list can be long
			return first, nil
		}
	}
	values := make([]any, 0, len(given.forms))
	for i, forms := range given.forms {
		fits := slices.IndexFunc(forms, func(form any) bool {
			if !given.list {
				return a.allows(asCUE(form))
			}
			return a.allows(asCUE(append(values, form), len(given.forms)-i-1))
		})
		if fits < 0 {
			return nil, fmt.Errorf("%s is not what it takes, %v", strings.Join(given.shown, ", "), a.Type)
		}
		values = append(values, forms[fits])
	}
	if given.list {
		return values, nil
	}
	return values[0], nil
}

// numberOr is the number that the word is, an integer with fraction behind it, or the word itself if it is none.
func numberOr(word, fraction string) any {
	switch {
	case !writtenNumber.MatchString(word):
		return word
	case strings.ContainsAny(word, ".eE"):
		return json.Number(word)
	}
	return json.Number(word + fraction)
}

// allows says whether the argument can be the value.
func (a commandArgument) allows(value cue.Value) bool { return a.Type.Unify(value).Validate() == nil }

// asCUE is a value of the command line in CUE, a list with as many unknown elements behind it. It goes by JSON, in which
// a number has all its digits.
func asCUE(value any, unknown ...int) cue.Value {
	data, err := json.Marshal(value)
	ctx := cuecontext.New()
	if err != nil {
		return ctx.CompileString("_|_")
	}
	data = bytes.ReplaceAll(data, []byte("\ufeff"), []byte(`\ufeff`)) // CUE takes no such character in its text
	for _, n := range unknown {
		data = append(bytes.TrimSuffix(data, []byte("]")), strings.Repeat(", _", n)+"]"...)
	}
	return ctx.CompileBytes(data)
}

// arguments are the arguments of the row, each as what it can still be beside the values of others.
func (r commandRow) arguments(values map[string]any) (map[string]cue.Value, error) {
	it, err := r.Argument.Unify(asCUE(values)).Fields(cue.Optional(true))
	if err != nil {
		return nil, err
	}
	arguments := map[string]cue.Value{}
	for it.Next() {
		arguments[it.Selector().Unquoted()] = it.Value()
	}
	return arguments, nil
}

// values are the given arguments, and false for a bool that is not given. What one can be may depend on another, so each
// is read beside those read before it, and one that does not fit has its turn again after the others.
func (r commandRow) values(given map[string]givenValue) (map[string]any, error) {
	values := map[string]any{}
	open := make([]commandArgument, 0, len(r.Fields))
	for _, a := range r.Fields {
		_, ok := given[a.Name]
		if a.flag() && !ok {
			values[a.Name] = false
		}
		if ok {
			open = append(open, a)
		}
	}
	slices.SortStableFunc(open, func(a, b commandArgument) int { return cmp.Compare(order(a), order(b)) })
	for len(open) > 0 {
		var wrong error
		left := make([]commandArgument, 0, len(open))
		for _, a := range open {
			arguments, err := r.arguments(values)
			if err != nil {
				return nil, err
			}
			a.Type = arguments[a.Name]
			value, err := a.value(given[a.Name])
			if err != nil {
				left, wrong = append(left, a), errors.Join(wrong, fmt.Errorf("%s: %w", r.nameOf(a), err))
				continue
			}
			values[a.Name] = value
		}
		if len(left) == len(open) {
			return nil, wrong
		}
		open = left
	}
	return values, nil
}

// order puts the bools first, on which the others may depend.
func order(a commandArgument) int {
	if a.flag() {
		return 0
	}
	return 1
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

// filled is the given arguments and the defaults of the others, which may depend on them, when the definition has them.
func (r commandRow) filled(given map[string]givenValue) (spec.Opaque, error) {
	values, err := r.values(given)
	if err != nil {
		return nil, err
	}
	arguments, err := r.arguments(values)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, a := range r.Fields {
		if _, ok := values[a.Name]; ok {
			continue
		}
		if byDefault := writtenDefault(arguments[a.Name]); byDefault.Exists() {
			values[a.Name] = byDefault
		} else if a.Required {
			missing = append(missing, r.typedAs(a))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("it needs %s", strings.Join(missing, " and "))
	}
	filled := r.Argument.Unify(asCUE(values))
	if err := filled.Validate(cue.Concrete(true), cue.Final()); err != nil {
		return nil, err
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
