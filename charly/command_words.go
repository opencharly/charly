package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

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
	if len(row.Path) > 0 {
		config = spec.Opaque{strings.Join(row.Path, " "): config}
	}
	return commandCall{Row: row, Config: config, Format: r.format}, nil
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
		r.typed[r.row.Rest] = append([]string{word}, words...)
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
		r.typed[r.row.Fields[i].Name] = true
		return words, nil
	}
	if !given {
		if len(words) == 0 {
			return nil, fmt.Errorf("%s needs a value", name)
		}
		value, words = words[0], words[1:]
	}
	if i < 0 {
		if !slices.Contains(outputFormats, value) {
			return nil, fmt.Errorf("%s: it is %s, not %q", name, strings.Join(outputFormats, " or "), value)
		}
		r.format = value
		return words, nil
	}
	return words, r.set(r.row.Fields[i], name, value)
}

// set gives an argument the word typed for it, as a value of its type.
func (r *commandReader) set(a commandArgument, typedAs, word string) error {
	value, err := a.value(word)
	if err != nil {
		return fmt.Errorf("%s: %w", typedAs, err)
	}
	if a.List {
		list, _ := r.typed[a.Name].([]any)
		r.typed[a.Name] = append(list, value)
		return nil
	}
	if _, twice := r.typed[a.Name]; twice {
		return fmt.Errorf("%s is typed twice", typedAs)
	}
	r.typed[a.Name] = value
	return nil
}

// value is a word as a value of the argument's type: a text, or where that is none a number.
func (a commandArgument) value(word string) (any, error) {
	kind := a.Type.IncompleteKind()
	allowed := func(v any) bool { return a.Type.Unify(cuecontext.New().Encode(v)).Err() == nil }
	if kind&cue.StringKind != 0 && allowed(word) {
		return word, nil
	}
	if kind&cue.NumberKind != 0 {
		if n, err := strconv.ParseInt(word, 10, 64); err == nil && allowed(n) {
			return n, nil
		}
		if n, err := strconv.ParseFloat(word, 64); err == nil && allowed(n) {
			return n, nil
		}
	}
	return nil, fmt.Errorf("%q is not what it takes, %v", word, a.Type)
}

// config is every argument by its name: those typed, and the defaults of the others.
func (r *commandReader) config() (spec.Opaque, error) {
	var missing []string
	for _, a := range r.row.Fields {
		if _, ok := r.typed[a.Name]; ok {
			continue
		}
		if a.flag() {
			r.typed[a.Name] = false
		}
		if a.Required {
			missing = append(missing, r.row.typedAs(a))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("it needs %s", strings.Join(missing, " and "))
	}
	filled := r.row.Argument.Unify(cuecontext.New().Encode(r.typed))
	if err := filled.Validate(cue.Concrete(true), cue.Final()); err != nil {
		return nil, err
	}
	data, err := filled.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var config spec.Opaque
	return config, errors.Join(json.Unmarshal(data, &config))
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
			options = options || row.asOption(a.Name)
		}
		if options {
			words = append(words, "[options]")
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
		if len(row.Path) >= len(path) && slices.Equal(row.Path[:len(path)], path) {
			rows = append(rows, row)
		}
	}
	if len(rows) != 1 {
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
	if v, ok := a.Type.Default(); ok && !a.flag() && !a.List {
		return fmt.Sprintf("%s\nIts default is %v.", a.Text, v)
	}
	return a.Text
}

func indented(text string) string {
	return "  " + strings.ReplaceAll(text, "\n", "\n  ") + "\n"
}
