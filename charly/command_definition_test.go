package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/spec"
)

// withCommands is the tree of a plugin with its document and what its schema defines for its commands.
func withCommands(definitions, document string) map[string]string {
	return map[string]string{
		"charly.yml":         document,
		"cue.mod/module.cue": "module: \"example.com/commands@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
		"schema/command.cue": "package schema\n\nimport (\n\t\"list\"\n\t\"net\"\n\t\"strings\"\n\t\"github.com/opencharly/spec/schema\"\n)\n\n_used: [schema.#Name, list.MaxItems(9), net.IPv4, strings.MinRunes(1)]\n" + definitions,
	}
}

func filesOf(files map[string]string) fstest.MapFS {
	tree := fstest.MapFS{}
	for name, text := range files {
		tree[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return tree
}

// defined is the definition of the one command word x.
func defined(t *testing.T, definition string) (commandDefinition, error) {
	t.Helper()
	return definedCommand(servingPlugin{Key: "x", Tree: filesOf(withCommands(definition, "")), Words: []spec.Key{"subcommand:x"}}, "x")
}

const boxDefinition = `
// Work with boxes.
#XSubcommand: schema.#CommandTable & {
	// Start a project.
	"new project": {deadline: "60s", argument: close({
		// Where it goes.
		dir!: string
	}), place: ["dir"]}
	// Start something else.
	new: {deadline: "60s", argument: close({
		// What it is.
		what?: string
	}), place: ["what"]}
	// Align the pins.
	reconcile: {deadline: "10m", argument: close({
		// The repositories to align. All of them without one.
		repository?: [...string]
		// Only say what would change.
		check?: bool
	}), place: ["repository"]}
	// Build a box.
	// It takes a while.
	build: {deadline: "6h", mutates: true, argument: close({
		// The box.
		box!: schema.#Name
		// The form of the artifact.
		form: *"image" | "disk"
		// A tag it gets.
		tag?: [...string]
		// How many steps run at once.
		job?: int & >0
		// A share of the memory, or all.
		memory?: number | "all"
		// A label it gets, no more than two.
		label?: [...string] & list.MaxItems(2)
		// Where it is built.
		platform: *["host"] | [...string]
		// How it is packed.
		pack?: *"zstd" | "gzip"
		// Only show the steps.
		dry_run: *false | bool
	}), place: ["box"]}
}
`

const cmdDefinition = `
// Run a tool in a deployment.
#XSubcommand: schema.#CommandRow & {deadline: "24h", argument: close({
	// The deployment.
	deployment!: schema.#Name
	// The tool and its arguments.
	tool!: [string, ...string]
	// The account it runs as.
	user!: string
}), place: ["deployment"], rest: "tool"}
`

// TestACommandLineIsReadByItsDefinition: every word is read as the type of its argument, a default fills in what is
// not typed, and what the definition does not have is refused (D-CLI-8).
func TestACommandLineIsReadByItsDefinition(t *testing.T) {
	t.Parallel()
	box, err := defined(t, boxDefinition)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := defined(t, cmdDefinition)
	if err != nil {
		t.Fatal(err)
	}
	num, err := defined(t, "// Add.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({\n// N.\nn?: int\n// F.\nf?: float\n// P.\npart?: [...number]}), rest: \"part\"}\n")
	if err != nil {
		t.Fatal(err)
	}
	path, err := defined(t, "// Do.\n#XSubcommand: schema.#CommandTable & {\n// T.\ntag: {deadline: \"1m\", argument: close({\n// T.\ntag?: int\n// A.\nargument?: string\n// M.\nm?: int & >tag})}}\n")
	if err != nil {
		t.Fatal(err)
	}
	short, err := defined(t, "// Do.\n#XSubcommand: schema.#CommandTable & {\n// A.\na: {deadline: \"1m\", argument: close({\n// L.\nl: [string, ...string]})}\n// B.\n\"a b\": {deadline: \"1m\", argument: close({\n// N.\nn!: int})}}\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		definition      commandDefinition
		line, want, err string
		format          string
	}{
		{definition: path, line: "tag --m 3", err: "--m: "},
		{definition: box, line: "new project ./web", want: `{"new project":{"dir":"./web"}}`},
		{definition: box, line: "new projects", want: `{"new":{"what":"projects"}}`},
		{definition: box, line: "new", want: `{"new":{}}`},
		{definition: box, line: "reconcile", want: `{"reconcile":{"check":false}}`},
		{definition: box, line: "reconcile a --check b", want: `{"reconcile":{"check":true,"repository":["a","b"]}}`},
		{definition: box, line: "build web", want: `{"build":{"box":"web","dry_run":false,"form":"image","pack":"zstd","platform":["host"]}}`},
		{definition: box, line: "build --dry-run --form disk --tag x --tag=y=z --job 3 web --format json", want: `{"build":{"box":"web","dry_run":true,"form":"disk","job":3,"pack":"zstd","platform":["host"],"tag":["x","y=z"]}}`, format: "json"},
		{definition: box, line: "build web --memory all --format=text", want: `{"build":{"box":"web","dry_run":false,"form":"image","memory":"all","pack":"zstd","platform":["host"]}}`, format: "text"},
		{definition: box, line: "build web --memory 0.5", want: `{"build":{"box":"web","dry_run":false,"form":"image","memory":0.5,"pack":"zstd","platform":["host"]}}`},
		{definition: cmd, line: "web --user root ls --all -l --user x", want: `{"deployment":"web","tool":["ls","--all","-l","--user","x"],"user":"root"}`},
		{definition: box, line: "build web --job 9007199254740993", want: `{"build":{"box":"web","dry_run":false,"form":"image","job":9007199254740993,"pack":"zstd","platform":["host"]}}`},
		{definition: box, line: "build web --memory=-0.12345678901234567890123", want: `{"build":{"box":"web","dry_run":false,"form":"image","memory":-0.12345678901234567890123,"pack":"zstd","platform":["host"]}}`},
		{definition: box, line: "build web --platform arm --pack gzip --tag=--dry-run", want: `{"build":{"box":"web","dry_run":false,"form":"image","pack":"gzip","platform":["arm"],"tag":["--dry-run"]}}`},
		{definition: short, line: "a b --n 1", want: `{"a b":{"n":1}}`},
		{definition: short, line: "a b --n=", err: `--n: "" is not what it takes, int`},
		{definition: short, line: "a", err: "it needs --l <l>"},
		{definition: num, line: "-4 3", err: "it has no option -4"},
		{definition: num, line: "--f 2 --n=-4 3 5e1 -4", want: `{"f":2.0,"n":-4,"part":[3,5E+1,-4]}`},
		{definition: num, line: "3 x", err: `part: "x" is not what it takes, [...number]`},
		{definition: num, line: "--n 007", err: `--n: "007" is not what it takes, int`},
		{definition: num, line: "--n 1.5", err: `--n: "1.5" is not what it takes, int`},
		{definition: num, line: "--f inf", err: `--f: "inf" is not what it takes, float`},
		{definition: box, line: "build web --form tape --job 0", err: "--form: \"tape\" is not what it takes, *\"image\" | \"disk\"\n--job: \"0\" is not"},
		{definition: box, line: "build web --tag --dry-run", err: "--tag needs a value, and --dry-run is an option: a value that starts with - is typed --tag=--dry-run"},
		{definition: box, line: "build web --label a --label b --label c", err: "label"},
		{definition: box, line: "build w\xffb", err: "is not UTF-8"},
		{definition: box, line: "build web --dry-run --dry-run", err: "--dry-run is typed twice"},
		{definition: box, line: "build web --format json --format text", err: "--format is typed twice"},
		{definition: box, line: "--format json build web", err: "its subcommand is typed first, before --format"},
		{definition: box, line: "build web --dry_run", err: "it has no option --dry_run"},
		{definition: box, line: "build --box web", err: "it has no option --box"},
		{definition: box, line: "build web -d", err: "it has no option -d"},
		{definition: box, line: "build web --job many", err: `--job: "many" is not what it takes`},
		{definition: box, line: "build web --job 0", err: `--job: "0" is not what it takes`},
		{definition: box, line: "build web --form tar", err: `--form: "tar" is not what it takes, *"image" | "disk"`},
		{definition: box, line: "build Web", err: `box: "Web" is not what it takes`},
		{definition: box, line: "build web --form disk --form image", err: "--form is typed twice"},
		{definition: box, line: "build web --form", err: "--form needs a value"},
		{definition: box, line: "build web --format yaml", err: `--format: it is text or json, not "yaml"`},
		{definition: box, line: "reconcile --check=false", err: "--check takes no value"},
		{definition: box, line: "build", err: "it needs <box>"},
		{definition: box, line: "build web two", err: `"two" is one word too many`},
		{definition: box, line: "gone web", err: `it has no subcommand "gone web"`},
		{definition: cmd, line: "web", err: "it needs <tool>... and --user <user>"},
	} {
		call, err := c.definition.read(strings.Fields(c.line))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%q: %v, want the error %q", c.line, err, c.err)
			}
			continue
		}
		got, _ := json.Marshal(call.Config)
		if err != nil || string(got) != c.want || call.Format != c.format {
			t.Errorf("%q: %s, format %q, %v, want %s", c.line, got, call.Format, err, c.want)
		}
	}
}

// TestAListIsReadByTheTypeOfItsElements, however its definition is put together.
func TestAListIsReadByTheTypeOfItsElements(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ argument, line, want string }{
		{"l?: [...string]", "", `{}`},
		{"l: [...string]", "", `{"l":[]}`},
		{"l: *[] | [...string]", "", `{"l":[]}`},
		{"l?: *[] | [...string]", "", `{"l":[]}`},
		{"l?: *[] | [...string]", "--l a", `{"l":["a"]}`},
		{"l: #Tags", "", `{"l":["a"]}`},
		{"l: #Tags", "--l b --l c", `{"l":["b","c"]}`},
		{"l: (*[\"a\"] | [...string]) & list.MaxItems(2)", "--l b", `{"l":["b"]}`},
		{"l: #Tags & [...schema.#Name]", "--l B", ""},
		{"l?: [...string] | [...int]", "--l 1 --l a", `{"l":["1","a"]}`},
		{"l?: [...int] | [...string]", "--l 1", `{"l":["1"]}`},
		{"l?: [...(int | \"all\")]", "--l 1 --l all", `{"l":[1,"all"]}`},
		{"l?: [...float]", "--l 1 --l 2.5", `{"l":[1.0,2.5]}`},
		{"l?: [...bool]", "", ""},
		{"l: #Deep", "", `{"l":["a"]}`},
		{"l?: #Deep & list.MaxItems(2)", "", `{"l":["a"]}`},
		{"l?: *[\"a\"] | #Open", "", `{"l":["a"]}`},
		{"l?: *[\"a\"] | #Open", "--l b", `{"l":["b"]}`},
		{"l: {#Tags}", "", `{"l":["a"]}`},
		{"l?: *[\"a\"] | ([...string] & list.MinItems(1))", "", `{"l":["a"]}`},
		{"l?: *[] | ([...string] & list.MaxItems(2))", "", `{"l":[]}`},
		{"l?: [...string] & list.MinItems(1)", "", `{}`},
		{"l?: [...string] & list.MinItems(2)", "--l a --l b", `{"l":["a","b"]}`},
		{"l?: [...string] & list.MinItems(2)", "--l a", ""},
		{"l: [...string] & list.MinItems(1)", "", ""},
		{"l!: [...string]", "", ""},
		{"l?: [int, ...string]", "--l 1 --l=-2", `{"l":[1,"-2"]}`},
		{"l?: [string, ...int]", "--l 5 --l 3", `{"l":["5",3]}`},
		{"l?: [int, float]", "--l 5 --l 3", `{"l":[5,3.0]}`},
		{"l?: \"yes\"", "", `{}`},
		{"l!: \"yes\"", "", ""},
		{"l!: \"yes\"", "--l yes", `{"l":"yes"}`},
		{"l: \"yes\"", "", `{"l":"yes"}`},
		{"l?: [\"a\", ...string]", "", `{}`},
		{"l!: [\"a\", ...string]", "--l a", `{"l":["a"]}`},
		{"b!: string\n// L.\nl?: *b | string", "--b q", `{"b":"q","l":"q"}`},
		{"b!: string\n// L.\nl: *\"\\(b).log\" | string", "--b q", `{"b":"q","l":"q.log"}`},
		{"b!: string\n// L.\nl: *\"\\(b).log\" | string", "--b q --l z", `{"b":"q","l":"z"}`},
		{"b?: string\n// L.\nl?: *b | string", "", `{}`},
		{"b?: string\n// L.\nl: *b | string", "", ""},
		{"b?: int\n// L.\nl?: int & >b", "--b 1 --l 2", `{"b":1,"l":2}`},
		{"b?: int\n// L.\nl?: int & >b", "--b 2 --l 1", ""},
		{"b?: int\n// L.\nl?: int & >b", "", `{}`},
		{"b: *false | bool\n// L.\nl?: string\nif b {l!: string}", "", `{"b":false}`},
		{"b: *false | bool\n// L.\nl?: string\nif b {l!: string}", "--b", ""},
		{"b: *false | bool\n// L.\nl?: string\nif b {l!: string}", "--b --l a", `{"b":true,"l":"a"}`},
		{"l?: ([...string] | [...int]) & list.MinItems(2)", "--l 1 --l 2", `{"l":["1","2"]}`},
		{"l?: ([...schema.#Name] | [...int]) & list.MaxItems(2)", "--l 1 --l 2", `{"l":[1,2]}`},
		{"l?: [...int] & list.UniqueItems()", "--l 1 --l 1", ""},
		{"l?: *\"x\" | string\n// B.\nb: *l | string", "", `{"b":"x","l":"x"}`},
		{"l?: *\"x\" | string\n// B.\nb?: *l | string", "", `{"b":"x","l":"x"}`},
		{"b?: *l | string\n// L.\nl?: *\"x\" | string", "--l y", `{"b":"y","l":"y"}`},
		{"l?: int\n// M.\nm?: int & >l", "--m 3", ""},
		{"l!: int\n// B.\nb: *(l+1) | int", "--b 9 --l 1", `{"b":9,"l":1}`},
		{"d?: *20 | int\n// C.\nc: *l | int\n// L.\nl: *10 | (int & <=d)", "--l 15", `{"c":15,"d":20,"l":15}`},
		{"l: *10 | (int & <=d)\n// C.\nc: *l | int\n// D.\nd?: *20 | int", "--l 15", `{"c":15,"d":20,"l":15}`},
		{"l!: int\n// B.\nb: *(l+1) | int", "--l 1", `{"b":2,"l":1}`},
		{"l?: *1 | int\n// B.\nb: *(l+1) | int", "--b 9", `{"b":9,"l":1}`},
		{"l?: *\"x\" | string\n// B.\nb: *\"no\" | \"yes\"\nif l != _|_ {b: \"yes\"}", "", `{"b":"yes","l":"x"}`},
		{"l: *false | bool\n// B.\nb: *false | bool\nif l if !b {_|_}", "--l --b", `{"b":true,"l":true}`},
		{"l: *false | bool\n// B.\nb: *false | bool\nif l if !b {_|_}", "--l", ""},
		{"l: *false | bool\n// B.\nb: *false | bool\n_one: true & !(l & b)", "--l --b", ""},
		{"l?: ([\"x\"] | [int, int]) & list.MinItems(2)", "--l b", ""},
		{"l?: [string, bool]", "", ""},
		{"b: *(l+1) | int\n// L.\nl?: int", "--b 9", `{"b":9}`},
		{"b: *(l+1) | int\n// L.\nl!: int", "--b 9 --l 1", `{"b":9,"l":1}`},
		{"n?: int\n// L.\nl?: int & >n & (int | bool)", "--l 3 --n 2", `{"l":3,"n":2}`},
		{"l!: [*\"a\" | string, ...string]", "--l b", `{"l":["b"]}`},
		{"l?: ([...bool] | [...string]) & list.MinItems(1)", "", ""},
		{"l?: [...string] & [...(string | bool)] & list.MinItems(1)", "", `{}`},
		{"l?: [...(string | int)] & [...int]", "--l 3", `{"l":[3]}`},
		{"n!: int\n// L.\nl?: [...(int & <n)]", "--l 3 --n 2", ""},
		{"n?: int\n// L.\nl?: bool\nif n != _|_ {l: true}", "--n 1", ""},
		{"b!: \"q\" | \"r\"\n// L.\nl?: string\nif b == \"q\" {late!: string}", "--b q", ""},
		{"l?: ([...int] & list.MinItems(2)) | [\"all\"]", "--l 1", ""},
		{"l?: ([...int] & list.MinItems(2)) | [\"all\"]", "--l 1 --l 2", `{"l":[1,2]}`},
		{"v: *false | bool\n// L.\nl?: string\nif v {_h: 2}\n_h: *1 | int", "--v --l a", `{"l":"a","v":true}`},
		{"b: *\"q\" | string\n// L.\nl?: *b | string", "--b r", `{"b":"r","l":"r"}`},
		{"b: *\"q\" | string\n// L.\nl: *\"\\(b).log\" | string", "--b r", `{"b":"r","l":"r.log"}`},
		{"b: *\"q\" | string\n// L.\nl?: *\"\\(b).log\" | string", "", `{"b":"q","l":"q.log"}`},
		{"b: *\"q\" | string\n// L.\nl?: *[b] | [...string]", "--b r", `{"b":"r","l":["r"]}`},
		{"b: *\"q\" | string\n// L.\nl: b", "--b r", `{"b":"r","l":"r"}`},
		{"b: *10 | int\n// L.\nl?: int & <=b", "--b 20 --l 15", `{"b":20,"l":15}`},
		{"b: *10 | int\n// L.\nl?: int & <=b", "--l 15 --b 20", `{"b":20,"l":15}`},
		{"b: *10 | int\n// L.\nl?: int & <=b", "--l 15", ""},
		{"b: *10 | int\n// L.\nl?: int & <=b", "--l 5 --b 3", ""},
		{"b: *2 | int\n// L.\nl?: [...string] & list.MaxItems(b)", "--b 3 --l 1 --l 2 --l 3", `{"b":3,"l":["1","2","3"]}`},
		{"l?: int & <=c\n// C.\nc: *10 | (int & <=b)\n// B.\nb: *10 | int", "--l 15 --c 20 --b 30", `{"b":30,"c":20,"l":15}`},
		{"l?: [...(*\"image\" | \"disk\")]", "--l disk", `{"l":["disk"]}`},
		{"b!: string\n// L.\nl: *[b] | [...string]", "--b q", `{"b":"q","l":["q"]}`},
		{"l?: [...int] | [...number]", "--l 1.5", `{"l":[1.5]}`},
		{"l?: [int, ...string]", "--l 1 --l a", `{"l":[1,"a"]}`},
		{"l: [string, ...string]", "", ""},
		{"l: [string, ...string]", "--l a", `{"l":["a"]}`},
		{"l?: [...string]", "--l=\ufeffa", "{\"l\":[\"\ufeffa\"]}"},
	} {
		definition, err := defined(t, "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({\n// L.\n"+c.argument+"})}\n#Open: [...string]\n#Tags: *[\"a\"] | #Open\n#Deep: #Tags\n")
		var call commandCall
		if err == nil {
			call, err = definition.read(strings.Fields(c.line))
		}
		got, _ := json.Marshal(call.Config)
		if c.want == "" && (err == nil || !strings.Contains(err.Error(), "l")) || c.want != "" && (err != nil || string(got) != c.want) {
			t.Errorf("%s, %q: %s, %v, want %q", c.argument, c.line, got, err, c.want)
		} else if err != nil {
			t.Logf("%s, %q: %v", c.argument, c.line, err)
			if strings.Contains(err.Error(), "#XSubcommand") {
				t.Errorf("%s, %q: %v, in the words of CUE", c.argument, c.line, err)
			}
		}
	}
}

// TestWhatIsWrongIsSaidInTheWordsTyped: by the names on the command line, and never in the words of CUE.
func TestWhatIsWrongIsSaidInTheWordsTyped(t *testing.T) {
	for _, c := range []struct{ argument, line, err string }{
		{"b?: string\n// L.\nl: *b | string", "", "it needs --l <l>"},
		{"l!: string\n// M.\nm: *\"\\(l).log\" | string", "", "it needs --l <l>"},
		{"b: *false | bool\n// L.\nl?: string\nif b {l!: string}", "--b", "it needs --l <l>"},
		{"l?: [...int] & list.UniqueItems()", "--l 1 --l 1", "--l: a list of these 2 is not what it takes, [...int]"},
		{"b?: int & >l\n// L.\nl?: int", "--b 1 --l 2", `--b: "1" is not what it takes, int & >2`},
		{"l?: ([...int] & list.MinItems(2)) | [\"all\"]", "--l 1", `--l: "1" is not what it takes, [...int] & list.MinItems(2) or ["all"]`},
	} {
		definition, err := defined(t, "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({\n// B.\n"+c.argument+"})}\n")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := definition.read(strings.Fields(c.line)); err == nil || err.Error() != c.err {
			t.Errorf("%s, %q: %v, want %s", c.argument, c.line, err, c.err)
		}
	}
}

// TestAListOfWordsMayHaveARule: a definition that is a list `args` is one with a rule on it too (D-PLUG-9).
func TestAListOfWordsMayHaveARule(t *testing.T) {
	definition, err := defined(t, "// It.\n#XSubcommand: {args!: [...string] & list.MinItems(1)}\n")
	if err != nil || definition.Open.Deadline != openDeadline || len(definition.Rows) > 0 {
		t.Errorf("%+v, %v", definition, err)
	}
}

// TestALongListIsReadOnce: a shell writes every file of a directory for a `*`, and one of them may not fit. What reading
// a list allocates grows with its length, and with the square of it when the list is read again for each word. A time
// would say how busy the host is.
func TestALongListIsReadOnce(t *testing.T) {
	const few, many = 250, 1000
	for _, c := range []struct{ element, word, last, err string }{
		{element: "string", word: "file", last: "README.md"},
		{element: "int", word: "7", last: "8"},
		{element: "schema.#Name", word: "file", last: "README.md", err: "command line: l: \"README.md\" is not what it takes, "},
	} {
		definition, err := defined(t, "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({\n// L.\nl?: [..."+c.element+"]}), place: [\"l\"]}\n")
		if err != nil {
			t.Fatal(err)
		}
		allocated := func(length int) float64 {
			return testing.AllocsPerRun(1, func() {
				call, err := definition.read(append(slices.Repeat([]string{c.word}, length), c.last))
				list, _ := call.Config["l"].([]any)
				if c.err == "" && (err != nil || len(list) != length+1) || c.err != "" && (err == nil || !strings.HasPrefix("command line: "+err.Error(), c.err) || len(err.Error()) > 200) {
					t.Errorf("%s: %d of %d words, %v", c.element, len(list), length+1, err)
				}
			})
		}
		if less, more := allocated(few), allocated(many); more > 2*many/few*less {
			t.Errorf("%s: %d words make %.0f allocations, and %d make %.0f", c.element, few, less, many, more)
		} else {
			t.Logf("%s: %.0f and %.0f allocations", c.element, less, more)
		}
	}
}

// TestADefinitionThatBreaksARuleIsALoadError names the command and the argument (D-CLI-8).
func TestADefinitionThatBreaksARuleIsALoadError(t *testing.T) {
	t.Parallel()
	row := func(rest string) string {
		return "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", " + rest + "}\n"
	}
	const a, list = "\n// A.\na!: string\n", "\n// L.\nl?: [...string]\n"
	for definition, want := range map[string]string{
		row("argument: close({a?: string})"):                                                                               "the argument a has no doc comment",
		"#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({})}\n":                                     "its definition has no doc comment",
		"// It.\n#XSubcommand: schema.#CommandTable & {new: {deadline: \"1m\", argument: close({})}}\n":                    "new: it has no doc comment",
		"// It.\n#XSubcommand: schema.#CommandTable & {\n// N.\nnew: {deadline: \"1m\", argument: close({a?: string})}}\n": "new: the argument a has no doc comment",
		"// It.\n#XSubcommand: schema.#CommandTable\n":                                                                     "it has no subcommand",
		"// It.\n#XSubcommand: schema.#CommandTable & {\n// N.\nNew: {deadline: \"1m\", argument: close({})}}\n":           "New",
		"// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"0s\", argument: close({})}\n":                             "deadline",
		"// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\"}\n":                                                  "it has no `argument`",
		row("argument: close({\n// R.\nrefresh?: bool})"):                                                                  "the argument refresh is the option --refresh, and charly itself has one of that name",
		row("argument: close({\n// R.\nhost_option?: string})"):                                                            "the argument host_option is the option --host-option",
		row("argument: close({\n// R.\nformat?: string})"):                                                                 "the argument format is the option --format",
		row("argument: close({\n// R.\nhelp?: bool})"):                                                                     "the argument help is the option --help",
		row("argument: close({\n// S.\ns?: {b: string}})"):                                                                 "the argument s is a struct, which no word can be",
		row("argument: close({\n// S.\ns?: [...bool]})"):                                                                   "the argument s is a bool, which no word can be",
		row("argument: close({\n// S.\ns?: bool | \"auto\"})"):                                                             "the argument s is a bool or something else",
		row("argument: close({\n// B.\nb!: string\n// S.\ns: b})"):                                                         "the argument s has no type until something else is typed",
		row("argument: close({\n// S.\ns?: 3 & !=3})"):                                                                     "argument.s: invalid value 3 (out of bound !=3)",
		row("argument: close({\n// S.\ns!: bool})"):                                                                        "the argument s is a bool that has to be typed",
		row("argument: close({\n// S.\ns?: true})"):                                                                        "the argument s is a bool that is always the same",
		row("argument: close({\n// S.\ns: *true | bool})"):                                                                 "the argument s is true by default",
		row("argument: close({\n// S.\ns!: *\"a\" | string})"):                                                             "the argument s has a default, and has to be typed",
		row("argument: close({" + a + "}), place: [\"b\"]"):                                                                "the argument b of `place` is not defined",
		row("argument: close({\n// F.\nf?: bool}), place: [\"f\"]"):                                                        "the argument f of `place` is a bool",
		row("argument: close({" + a + list + "}), place: [\"l\", \"a\"]"):                                                  "the argument l of `place` is a list, and not the last one typed",
		row("argument: close({" + a + list + "\n// M.\nm?: [...string]}), place: [\"l\"], rest: \"m\""):                    "the argument l of `place` is a list, and not the last one typed",
		row("argument: close({\n// A.\na: [string, ...string]\n// B.\nb?: string}), place: [\"b\", \"a\"]"):                "the argument a of `place` is required, and stands after b, which is not",
		row("argument: close({" + a + "\n// B.\nb?: string}), place: [\"b\", \"a\"]"):                                      "the argument a of `place` is required, and stands after b, which is not",
		row("argument: close({" + a + "}), rest: \"b\""):                                                                   "the argument b of `rest` is not defined",
		row("argument: close({" + a + "}), rest: \"a\""):                                                                   "the argument a of `rest` is no list",
		row("argument: close({" + list + "}), place: [\"l\"], rest: \"l\""):                                                "the argument l stands in `place` and in `rest`",
		row("argument: {a?: string}"):                                                                                      "its `argument` is not one closed struct",
		row("argument: close({\n// A.\n\"l-a\"!: string})"):                                                                "the argument \"l-a\" has a name that is none",
		row("argument: close({\n// A.\n\"l a\"!: string})"):                                                                "the argument \"l a\" has a name that is none",
		row("argument: close({\n// A.\nFoo?: string})"):                                                                    "the argument \"Foo\" has a name that is none",
		row("argument: close({\n// L.\nl?: bool\nif l == false {\n// M.\nm?: string}})"):                                   "the argument m stands only under a condition",
		row("argument: close({\n// L.\nl: *false | bool\nif !l {\n// M.\nm!: string}})"):                                   "the argument m stands only under a condition",
		row("argument: close({\n// L.\nl?: [bool, ...string]})"):                                                           "the argument l has the element 0, a bool, which no word can be",
		row("argument: close({#Common})}\n#Common: {\n// V.\nv: *false | bool\nif v {\n// W.\nw!: string}"):                "the argument w stands only under a condition",
		row("argument: #Common}\n#Common: {\n// V.\nv: *false | bool\nif v {\n// W.\nw!: string}"):                         "the argument w stands only under a condition",
		row("argument: close({\n// S.\ns?: [...bool] & list.MinItems(1)})"):                                                "the argument s is a bool, which no word can be",
		row("mutates: true, argument: close({\n// N.\nn!: [...schema.#Ref] @ref(pod)}), place: [\"n\"]"):                   "the argument n of `place` is a list of references",
		row("argument: close({a!: string}) | close({b!: string})"):                                                         "is not one closed struct",
		row("argument: {#A, l?: string}}\n#A: {a?: string"):                                                                "the argument l has no type: field not allowed",
		row("argument: close({\n// A.\na?: *\"x\" | string\nif a == \"x\" {\n// C.\nc?: string}})"):                        "the argument c stands only under a condition",
		row("argument: close({\n// N.\nn?: string\n// A.\na?: *\"x\" | string\nif a == \"x\" {\n// C.\nc?: string}})"):     "the argument c stands only under a condition",
		"// It.\n#XSubcommand: {args: [...k], k?: string}\n":                                                               "reference #XSubcommand.k not found",
		row("argument: close({\n// A.\na?: bool\nif a != _|_ {\n// B.\nb!: string}})"):                                     "the argument b stands only under a condition",
		"// It.\n#XSubcommand: {args!: [...string], deadline: \"-5s\"}\n":                                                  "its `deadline` is -5s, and has to be whole milliseconds above zero",
		"// It.\n#XSubcommand: {args!: [...string], deadline: \"0s\"}\n":                                                   "its `deadline` is 0s, and has to be",
		"// It.\n#XSubcommand: {args!: [...string], deadline: \"1500us\"}\n":                                               "its `deadline` is 1500us, and has to be",
		"// It.\n#XSubcommand: {args!: [...string], deadline: \"soon\"}\n":                                                 "invalid duration",
		row("argument: close({\n// N.\nn?: <1e400})"):                                                                      "the JSON Schema of its arguments: json: cannot unmarshal number 1E+400",
		"// It.\n#XSubcommand: {args!: [...string], deadline: *\"1m\" | \"2m\"}\n":                                         "its `deadline` has a default",
		"// It.\n#XSubcommand: {args!: [...string], schema.#CommandDeadline}\n":                                            "plugin x: its schema: ",
		"#YSubcommand: {}\n": "plugin x: its schema: it does not define #XSubcommand",
		"// It.\n#XSubcommand: schema.#CommandRow & {deadline: *\"1m\" | \"2m\", argument: close({})}\n": "its `deadline` has a default",
	} {
		_, err := defined(t, definition)
		if err == nil || !strings.HasPrefix(err.Error(), `command "x": `) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n%v, want %q", definition, err, want)
		}
	}
	for name, definition := range map[string]string{
		"an argument typed by place may have the name of an option of charly": row("argument: close({\n// D.\ndir!: string}), place: [\"dir\"]"),
		"the rest may too": row("argument: close({\n// H.\nhost?: [...string]}), rest: \"host\""),
		"one that mutates what no reference names locks no deployment":                   row("mutates: true, argument: close({\n// N.\nn!: string\n// T.\nt!: schema.#Ref @ref(pod)}), place: [\"n\", \"t\"]"),
		"one that mutates a deployment the first argument in place names as a reference": row("mutates: true, argument: close({\n// N.\nn!: schema.#Ref @ref(pod, vm)\n// F.\nf?: string}), place: [\"n\", \"f\"]"),
		"one that only reads may name a deployment":                                      row("argument: close({\n// N.\nn!: schema.#Ref @ref(pod)}), place: [\"n\"]"),
		"a subcommand may be named deadline":                                             "// It.\n#XSubcommand: schema.#CommandTable & {\n// D.\ndeadline: {deadline: \"1m\", argument: close({})}}\n",
		"one with a default is not required":                                             row("argument: close({\n// B.\nb: *\"x\" | string\n// C.\nc?: string}), place: [\"b\", \"c\"]"),
	} {
		if _, err := defined(t, definition); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	broken := schemaPlugin("odd", "// It.\n#GreetSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({a?: string})}\n", "subcommand:odd.greet")
	if _, err := composeDocumentSchema(append(schemaScope(), broken)); err == nil || !strings.Contains(err.Error(), `command "odd.greet": the argument a has no doc comment`) {
		t.Errorf("the load says %v", err)
	}
}

// TestHelpIsTheDocComments of the definition, its commands and their arguments (D-SCH-4).
func TestHelpIsTheDocComments(t *testing.T) {
	box, err := defined(t, boxDefinition)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := defined(t, cmdDefinition)
	if err != nil {
		t.Fatal(err)
	}
	const build = `charly x build [options] <box>
  Build a box.
  It takes a while.

<box>
  The box.

--form <form>
  The form of the artifact.
  Its default is "image".

--tag <tag>
  A tag it gets.

--job <job>
  How many steps run at once.

--memory <memory>
  A share of the memory, or all.

--label <label>
  A label it gets, no more than two.

--platform <platform>
  Where it is built.
  Its default is ["host"].

--pack <pack>
  How it is packed.
  Its default is "zstd".

--dry-run
  Only show the steps.
`
	const all = `charly x — Work with boxes.

charly x new project <dir>
  Start a project.

charly x new [<what>]
  Start something else.

charly x reconcile [options] [<repository>...]
  Align the pins.

charly x build [options] <box>
  Build a box.
  It takes a while.
`
	for line, want := range map[string]string{"build --help": build, "build web -h --nonsense": build, "--help": all, "": all, "gone --help": all, "new --help": "charly x new [<what>]\n  Start something else.\n\n<what>\n  What it is.\n", "new project --help": "charly x new project <dir>\n  Start a project.\n\n<dir>\n  Where it goes.\n"} {
		if call, err := box.read(strings.Fields(line)); err != nil || call.Help != want {
			t.Errorf("%q: %v\n%s", line, err, call.Help)
		}
	}
	if call, err := cmd.read([]string{"--help"}); err != nil || !strings.HasPrefix(call.Help, "charly x --user <user> <deployment> <tool>...\n  Run a tool in a deployment.\n") {
		t.Errorf("%v\n%s", err, call.Help)
	}
	if call, err := cmd.read(strings.Fields("web --user root git --help")); err != nil || call.Help != "" {
		t.Errorf("the help of the tool: %v\n%s", err, call.Help)
	}
}

// TestOneSubcommandIsHelpedLikeSeveral: the word has a summary, and its subcommand an entry.
func TestOneSubcommandIsHelpedLikeSeveral(t *testing.T) {
	one, err := defined(t, "// Look.\n#XSubcommand: schema.#CommandTable & {\n// At it.\nat: {deadline: \"1m\", argument: close({})}}\n")
	if call, wrong := one.read(nil); err != nil || wrong != nil || call.Help != "charly x — Look.\n\ncharly x at\n  At it.\n" {
		t.Errorf("%v, %v\n%s", err, wrong, call.Help)
	}
}

// TestCharlysHelpIsThatOfTheDefinitions (D-SCH-4): in the list of the commands, and for one named after `--help`.
func TestCharlysHelpIsThatOfTheDefinitions(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-x:v1": withCommands(boxDefinition+"// #OldSubcommand is for whoever writes it.\n#OldSubcommand: {args!: [...string]}\n", "x:\n  module: example.com/x\n  provide: {subcommand: {x: {}, old: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {x: '@github.com/opencharly/plugin-x:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for line, wants := range map[string][]string{
		"--help":       {"Work with boxes.", "x.old, a command of a plugin"},
		"--help x":     {"charly x — Work with boxes.", "charly x new project <dir>"},
		"--help x.old": {"Usage: charly x.old"},
	} {
		var cli CLI
		var commands map[string]pluginCommand
		var out strings.Builder
		cli.Plugins, commands = pluginCommands(r.commands())
		parser, err := kong.New(&cli, kong.Name("charly"), kong.Writers(&out, &out), kong.Exit(func(int) {}), kong.Help(commandHelp(commands)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = parser.Parse(strings.Fields(line))
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Errorf("charly %s lacks %q:\n%s", line, want, out.String())
			}
		}
	}
}

// TestTheDeadlineOfACommandIsThatOfItsCall (D-PROTO-8): the time its plugin takes to be there is no part of it. The clock
// of the test moves only while everything waits, so a slow machine changes nothing.
func TestTheDeadlineOfACommandIsThatOfItsCall(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-x:v1": withCommands("// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1s\", argument: close({})}\n", "x:\n  module: example.com/x\n  provide: {subcommand: {x: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {x: '@github.com/opencharly/plugin-x:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	const name = "github.com/opencharly/plugin-x@v1"
	synctest.Test(t, func(t *testing.T) {
		plugin := &recordingCommand{}
		running(t, name, overSocket(t, plugin), "subcommand:x", "run")
		all := &plugins.instances
		all.mu.Lock()
		there := all.byKey[name].done
		all.byKey[name].done = make(chan struct{})
		starting := all.byKey[name].done
		all.mu.Unlock()
		<-there
		time.AfterFunc(1500*time.Millisecond, func() { close(starting) })
		command, _ := parsedCommand(t, r, "x")
		if err := dispatchCommand(typedHere(t), command, "text"); err != nil || plugin.runs.Load() != 1 {
			t.Errorf("%v, after %d runs", err, plugin.runs.Load())
		}
	})
}

// TestACommandStartsWithWhatItsDefinitionSays: the plugin gets the arguments by name, the format somebody asked
// for and the deadline of the row, and it does not start for a line its definition refuses or for help.
func TestACommandStartsWithWhatItsDefinitionSays(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-x:v1": withCommands(boxDefinition+strings.Replace(cmdDefinition, "#X", "#Tool", 1)+"#OldSubcommand: {args!: [...string]}\n#AgedSubcommand: {args!: [...string], schema.#CommandDeadline..., deadline: \"1m\"}\n", "x:\n  module: example.com/x\n  provide: {subcommand: {x: {}, tool: {}, old: {}, aged: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nplugin: {x: '@github.com/opencharly/plugin-x:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, c := range []struct {
		word, line, format, config string
		deadline, sent             string
		runs                       int32
		err                        string
	}{
		{word: "x", line: "x build web", format: "text", config: `{"build":{"box":"web","dry_run":false,"form":"image","pack":"zstd","platform":["host"]}}`, deadline: "2159", runs: 1},
		{word: "x", line: "x reconcile", format: "json", config: `{"reconcile":{"check":false}}`, deadline: "59", sent: "json", runs: 1},
		{word: "x", line: "x reconcile --format text", format: "json", config: `{"reconcile":{"check":false}}`, deadline: "59", runs: 1},
		{word: "x.tool", line: "x.tool web --user me ls -l", format: "text", config: `{"deployment":"web","tool":["ls","-l"],"user":"me"}`, deadline: "863", runs: 1},
		{word: "x.old", line: "x.old a --help --format json", format: "text", config: `{"args":["a","--help","--format","json"]}`, deadline: "719", runs: 1},
		{word: "x.old", line: "x.old", format: "text", config: `{"args":[]}`, deadline: "719", runs: 1},
		{word: "x.aged", line: "x.aged a", format: "text", config: `{"args":["a"]}`, deadline: "59", runs: 1},
		{word: "x", line: "x build", format: "text", err: "command \"x\": it needs <box> (`charly x --help` says what it takes)"},
		{word: "x", line: "x build --help", format: "text"},
	} {
		plugin := &recordingCommand{}
		running(t, "github.com/opencharly/plugin-x@v1", overSocket(t, plugin), spec.Key("subcommand:"+strings.TrimPrefix(c.word, "x.")), "run")
		command, ok := parsedCommand(t, r, strings.Fields(c.line)...)
		if !ok {
			t.Fatalf("%s is not in the grammar", c.word)
		}
		err := dispatchCommand(typedHere(t), command, c.format)
		if c.err != "" && (err == nil || err.Error() != c.err) || c.err == "" && err != nil {
			t.Errorf("%q: %v, want %q", c.line, err, c.err)
		}
		if got := plugin.runs.Load(); got != c.runs {
			t.Errorf("%q: the plugin ran %d times, want %d", c.line, got, c.runs)
			continue
		}
		if c.runs == 0 {
			continue
		}
		first := plugin.first.Load()
		var in struct {
			Config json.RawMessage `json:"config"`
			Format string          `json:"format"`
		}
		var header spec.CallHeader
		if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(first.GetHeaderJson(), &header); err != nil {
			t.Fatal(err)
		}
		if string(in.Config) != c.config || in.Format != c.sent || !strings.HasPrefix(string(header.Deadline), c.deadline) {
			t.Errorf("%q: the plugin gets %s, deadline %s", c.line, first.GetInputJson(), header.Deadline)
		}
	}
}

// TestACommandNeedsADirectory: one is typed in a directory that somebody has removed, and its plugin is not started.
func TestACommandNeedsADirectory(t *testing.T) {
	gone, err := os.MkdirTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	command := pluginCommand{word: "x", commandServing: commandServing{Plugin: servingPlugin{Key: "plugin-x", Tree: filesOf(withCommands("#XSubcommand: {args!: [...string]}\n", ""))}}, holder: commandHolder("x")}
	reflect.ValueOf(command.holder).Elem().Field(0).Set(reflect.New(reflect.TypeOf(command.holder).Elem().Field(0).Type.Elem()))
	if err := dispatchCommand(withProject(t.Context(), projectHere(t.Context())), command, "text"); err == nil || !strings.HasPrefix(err.Error(), `command "x": getwd: `) {
		t.Errorf("%v", err)
	}
}
