package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/encoding/jsonschema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

const startedDefinitions = `
// Look at things.
#XSubcommand: schema.#CommandRow & {
	deadline: "2m"
	mutates:  true
	place: ["what"]
	argument: close({
		// What to look at.
		what!: schema.#Name
		// How close.
		near: *3 | int
		// Say more.
		loud?: bool
	})
}

// Work with parts.
#PartSubcommand: schema.#CommandTable & {
	// Every part.
	list: {deadline: "1m", argument: close({})}
	// One more part.
	add: {deadline: "1m", rest: "name", argument: close({
		// Its names.
		name!: [...string]
	})}
}

// The old way.
#OldSubcommand: {
	args!: [...string]
}
`

// askingForCommands is askingIn in a project whose built-in plugin x serves the commands x, x.part and x.old.
func askingForCommands(t *testing.T) (pb.CharlyClient, context.Context, string) {
	t.Helper()
	_, ctx := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n", "sub/readme": "", "other/charly.yml": "repo: acme/other\n"})
	knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}})
	x := builtinPlugin{Repo: "github.com/opencharly/plugin-x", Rev: "b0", Tag: "v0", Tree: filesOf(
		withCommands(startedDefinitions, "x:\n  module: example.com/x\n  provide: {subcommand: {x: {}, part: {}, old: {}}}\n"))}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	project, err := openProject(dir, "", []builtinPlugin{x}, repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	was := readProject
	readProject = func(context.Context, string) (*projectRegistry, error) { return project, nil }
	t.Cleanup(func() { readProject = was; *theProject = callProject{work: newCommandWork(false)} })
	theProject.dir, theProject.registered = dir, project
	return overSocket(t, coreHostServerFor("plugin-asker")), ctx, dir
}

// brokenProject makes the project of askingForCommands one that cannot be read.
func brokenProject() {
	readProject = func(context.Context, string) (*projectRegistry, error) { return nil, errors.New("it is broken") }
	theProject.registered, theProject.unread = nil, errors.New("it is broken")
}

// TestACommandReadsEveryCommand (D-PROTO-25): the entries come by namespace, word and path, with what the definitions say.
func TestACommandReadsEveryCommand(t *testing.T) {
	client, ctx, _ := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Command []spec.CommandReport `json:"command"`
	}
	if err := json.Unmarshal(answer.GetGet(), &value); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(value.Command))
	for _, r := range value.Command {
		if err := climodel.ValidateGenerated("#CommandReport", r); err != nil {
			t.Error(err)
		}
		got = append(got, strings.Join([]string{string(r.Namespace), string(r.Word), string(r.Path), string(r.Summary), string(r.Description), r.Deadline}, "|"))
	}
	want := []string{
		"|x||Look at things.|Look at things.|2m",
		"x|old||The old way.|The old way.|2h",
		"x|part|add|Work with parts.|One more part.|1m",
		"x|part|list|Work with parts.|Every part.|1m",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, ok := value.Command[1].Argument["properties"].(map[string]any)["args"].(map[string]any)["description"]; ok {
		t.Errorf("words without a doc comment are described: %v", value.Command[1].Argument)
	}
	look := value.Command[0]
	properties := look.Argument["properties"].(map[string]any)
	near := properties["near"].(map[string]any)
	if !look.Mutates || value.Command[1].Mutates || !slices.Equal(look.Place, []spec.ArgumentName{"what"}) || value.Command[1].Rest != "args" || value.Command[2].Rest != "name" {
		t.Errorf("%+v", value.Command)
	}
	if near["default"] != 3.0 || near["description"] != "How close." || properties["loud"].(map[string]any)["default"] != false {
		t.Errorf("the arguments: %v", properties)
	}
	if properties["what"].(map[string]any)["description"] != "What to look at." || look.Argument["additionalProperties"] != false {
		t.Errorf("the argument schema: %v", look.Argument)
	}
}

// TestTheCommandsAreThereInAProjectThatCannotBeRead: those of the built-in plugins, as on the command line.
func TestTheCommandsAreThereInAProjectThatCannotBeRead(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	brokenProject() // askingForCommands puts it back
	made, _ := exec.CallHeaderFromContext(ctx)
	plugin := &recordingCommand{}
	builtinPlugins = []builtinPlugin{builtinCommand("y")}
	builtinPlugins[0].Tree = filesOf(withCommands("// It.\n#YSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({})}\n", "y:\n  module: example.com/y\n  provide: {subcommand: {y: {}}}\n"))
	running(t, "github.com/opencharly/plugin-y@b0", overSocket(t, plugin), "subcommand:y", "run")
	if _, err := started(t, client, made, "subcommand:y", `{"config":{},"directory":"`+dir+`"}`); err != nil || plugin.runs.Load() != 1 {
		t.Errorf("%v, after %d runs", err, plugin.runs.Load())
	}
	if _, err := started(t, client, made, "subcommand:x", `{"config":{},"directory":"`+dir+`"}`); status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "cannot be read: it is broken") {
		t.Errorf("a command of the project: %v", err)
	}
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header}); err != nil || !strings.Contains(string(answer.GetGet()), `"word":"y"`) {
		t.Errorf("%s, %v", answer.GetGet(), err)
	}
	builtinPlugins[0].Tree = filesOf(withCommands("#YSubcommand: {}\n", "y:\n  module: example.com/y\n  provide: {subcommand: {y: {}}}\n"))
	if answer, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), `command "y"`) {
		t.Errorf("with a command that cannot be read: %s, %v", answer.GetGet(), err)
	}
}

// TestACommandThatCannotBeReadIsNamed: a list without it would hide that it is there.
func TestACommandThatCannotBeReadIsNamed(t *testing.T) {
	commands := map[string]commandServing{
		"y":    {Plugin: servingPlugin{Key: "plugin-y", Tree: filesOf(withCommands("#YSubcommand: {}\n", ""))}},
		"port": {Err: errors.New("resolves to a@1 and a@2")},
	}
	named := map[string]string{"y": `command "y"`, "port": `"port" resolves to a@1 and a@2`}
	_, err := commandReports(t.Context(), commands)
	for word, want := range named {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("command: %v, want %s", err, want)
		}
		err := pluginCommand{commandServing: commands[word], word: word}.start(t.Context(), spec.RunInput{Config: map[string]any{}, Directory: "/"})
		if status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), "run: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("run: %v, want %s", err, want)
		}
	}
}

// TestAMutatingCommandIsAcceptedAndNeedsItsProject (D-DEP-4): a command whose definition mutates a deployment named by
// its first place reference is accepted — core holds that lock now (deployment_lock_test.go) — and started outside a
// command it asks for its project, never for a lock it does not hold.
func TestAMutatingCommandIsAcceptedAndNeedsItsProject(t *testing.T) {
	served := commandServing{Plugin: servingPlugin{Key: "plugin-y", Tree: filesOf(withCommands(
		"// Y.\n#YSubcommand: schema.#CommandRow & {deadline: \"1m\", mutates: true, place: [\"n\"], argument: close({\n// N.\nn!: schema.#Ref @ref(pod)})}\n", ""))}}
	if _, err := commandReports(t.Context(), map[string]commandServing{"y": served}); err != nil {
		t.Errorf("a mutating command: %v", err)
	}
	err := pluginCommand{commandServing: served, word: "y"}.start(t.Context(), spec.RunInput{Config: map[string]any{"n": "web"}, Directory: "/"})
	if err == nil || strings.Contains(err.Error(), "holds no lock") || !strings.Contains(err.Error(), "no command made this call") {
		t.Errorf("run outside a command: %v", err)
	}
}

// dependentSays is what the schema says of each argument where they depend on each other.
const dependentSays = "What this argument takes can depend on the others, and charly checks it. A default is that of a call with no argument."

// TestTheSchemaOfTheArgumentsIsWhatCoreTakes: a caller that goes by it sends what core accepts, and the other way round.
func TestTheSchemaOfTheArgumentsIsWhatCoreTakes(t *testing.T) {
	t.Parallel()
	const form = "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1500ms\", argument: close(%s)}\n#Form: *\"x\" | \"y\"\n#Few: [...#Low]\n#Low: =~\"^[a-z]+$\"\n#Count: int & >=1\n#Any: _\n#Args: {\n// W.\nwhat!: string\n// F.\nform: #Form}\n"
	for argument, c := range map[string]struct {
		schema string
		sent   map[string]string // what comes of it, or the error
	}{
		"#Args": {
			`{"$defs":{"Form":{"enum":["x","y"]}},"additionalProperties":false,"properties":{"form":{"$ref":"#/$defs/Form","default":"x","description":"F."},"what":{"type":"string","description":"W."}},"required":["what"],"type":"object"}`,
			map[string]string{`{"what":"a"}`: `{"what":"a","form":"x"}`, `{"form":"y"}`: "it needs --what"}},
		`#Args & {what: =~"^a"}`: {
			`{"$defs":{"Form":{"enum":["x","y"]}},"additionalProperties":false,"properties":{"form":{"$ref":"#/$defs/Form","default":"x","description":"F."},"what":{"type":"string","pattern":"^a","description":"W."}},"required":["what"],"type":"object"}`,
			map[string]string{`{"what":"a"}`: `{"what":"a","form":"x"}`, `{"what":"b"}`: `what: "b" is not what it takes`}},
		"{\n// R.\nr: bool\n// S.\ns?: bool}": {
			`{"additionalProperties":false,"properties":{"r":{"type":"boolean","default":false,"description":"R."},"s":{"type":"boolean","default":false,"description":"S."}},"required":[],"type":"object"}`,
			map[string]string{`{}`: `{"r":false,"s":false}`, `{"s":true}`: `{"r":false,"s":true}`, `{"s":"yes"}`: "s: \"yes\" is not what it takes"}},
		"{\n// R.\nratio?: float\n// N.\nnear: *3 | int\n// L.\nlist?: [...int]\n// T.\ntext?: string}": {
			`{"additionalProperties":false,"properties":{"ratio":{"type":"number","description":"R."},"near":{"type":"integer","default":3,"description":"N."},"list":{"type":"array","items":{"type":"integer"},"description":"L."},"text":{"type":"string","description":"T."}},"required":[],"type":"object"}`,
			map[string]string{
				`{"ratio":3}`: `{"ratio":3.0,"near":3}`, `{"ratio":"x"}`: "ratio: \"x\" is not what it takes", `{"near":4.0}`: `{"near":4}`, `{"near":1e2}`: `{"near":100}`, `{"near":0.0}`: `{"near":0}`,
				`{"list":[1,2.0]}`: `{"list":[1,2],"near":3}`, `{"list":[1,2.5]}`: "--list: 2.5 is not what it takes, [...int]", `{"list":7}`: "list: 7 is not what it takes",
				`{"near":1e999999999}`: "near: 1e999999999 is not what it takes", `{"near":1e-999999999}`: "near: 1e-999999999 is not what it takes",
				`{"text":3}`: "text: 3 is not what it takes", `{"text":["a"]}`: "--text: a list of these 1 is not what it takes, string", `{"text":null}`: "text: null is not what it takes"}},
		"{\n// D.\nd?: list.Contains(\"a\") & [...string]\n// M.\nm?: list.MinItems(2) & [...string]\n// N.\nn?: !=\"\"\n}": {
			`{"additionalProperties":false,"properties":{"d":{"type":"array","items":{"type":"string"},"description":"D."},"m":{"type":"array","items":{"type":"string"},"minItems":2,"description":"M."},"n":{"not":{"const":""},"description":"N."}},"required":[],"type":"object"}`,
			map[string]string{`{"d":["a"],"m":["b","c"],"n":"x"}`: `{"d":["a"],"m":["b","c"],"n":"x"}`, `{"d":["b"]}`: "--d: a list of these 1 is not what it takes, list.Contains(\"a\") & [...string]", `{"m":["b"]}`: "--m: a list of these 1 is not what it takes, list.MinItems(2) & [...string]", `{"n":5}`: "n: 5 is not what it takes"}},
		"{\n// A.\na?: string & net.IPv4\n// L.\nl?: [...(string & net.IPv4)]\n// S.\ns?: string & #Any\n// P.\np?: string & strings.HasPrefix(\"x\")\n}": { // JSON Schema has no word for these rules
			`{"$defs":{"Any":true,"IPv4":true},"additionalProperties":false,"properties":{"a":{"$ref":"#/$defs/IPv4","type":"string","description":"A."},"l":{"type":"array","items":{"$ref":"#/$defs/IPv4","type":"string"},"description":"L."},"s":{"$ref":"#/$defs/Any","type":"string","description":"S."},"p":{"type":"string","description":"P."}},"required":[],"type":"object"}`,
			map[string]string{`{"a":"10.0.0.1","l":["10.0.0.2"],"s":"b","p":"xy"}`: `{"a":"10.0.0.1","l":["10.0.0.2"],"s":"b","p":"xy"}`, `{"a":"b"}`: `a: "b" is not what it takes`, `{"p":"y"}`: `p: "y" is not what it takes`}},
		"{\n// B.\nb?: string | [...string] & list.MinItems(1)}": {
			`{"additionalProperties":false,"properties":{"b":{"anyOf":[{"type":"string"},{"type":"array","items":{"type":"string"},"minItems":1}],"description":"B."}},"required":[],"type":"object"}`,
			map[string]string{`{"b":"q"}`: `{"b":"q"}`, `{"b":["q"]}`: `{"b":["q"]}`}},
		"{\n// D.\nd?: #Few & list.MatchN(>=1, \"a\") & list.MaxItems(3)\n// E.\ne?: [string, ...] & [...=~\"^e\"]\n// S.\ns?: #Few\n}": {
			`{"$defs":{"Few":{"items":{"$ref":"#/$defs/Low"},"type":"array"},"Low":{"pattern":"^[a-z]+$","type":"string"}},"additionalProperties":false,"properties":{"d":{"$ref":"#/$defs/Few","contains":{"const":"a"},"minContains":1,"maxItems":3,"type":"array","description":"D."},"e":{"minItems":1,"prefixItems":[{"type":"string"}],"type":"array","allOf":[{"items":{"pattern":"^e","type":"string"},"type":"array"}],"description":"E."},"s":{"$ref":"#/$defs/Few","description":"S."}},"required":[],"type":"object"}`,
			map[string]string{`{"d":["a","b"],"e":["e","ee"]}`: `{"d":["a","b"],"e":["e","ee"]}`, `{"d":["b"]}`: "--d: ", `{"e":["x"]}`: "--e: ", `{"d":["a","B"]}`: "--d: ", `{"d":["a","a","a","a"]}`: "--d: "}},
		"{\n// F.\nfast?: bool\n// C.\ncount: int\nif fast {count: *9 | int}\nif !fast {count: *3 | int}\n// P.\nport?: string | int\nif !fast {port?: int}}": {
			`{"additionalProperties":false,"properties":{"fast":{"$comment":"DEPENDENT","default":false,"description":"F."},"count":{"$comment":"DEPENDENT","default":3,"description":"C."},"port":{"$comment":"DEPENDENT","description":"P."}},"required":[],"type":"object"}`,
			map[string]string{`{}`: `{"fast":false,"count":3}`, `{"fast":true,"port":"a"}`: `{"fast":true,"count":9,"port":"a"}`, `{"port":80}`: `{"fast":false,"count":3,"port":80}`, `{"port":"a"}`: `port: "a" is not what it takes`}},
		"{\n// F.\nfast?: bool\n// W.\nwhat?: string\nif !fast {what!: string}}": {
			`{"additionalProperties":false,"properties":{"fast":{"$comment":"DEPENDENT","default":false,"description":"F."},"what":{"$comment":"DEPENDENT","description":"W."}},"required":[],"type":"object"}`,
			map[string]string{`{}`: "it needs --what", `{"fast":true}`: `{"fast":true}`}},
		"{\n// F.\nfast?: bool\n// W.\nwhat?: string\nif !fast {what: string}}": {
			`{"additionalProperties":false,"properties":{"fast":{"$comment":"DEPENDENT","default":false,"description":"F."},"what":{"$comment":"DEPENDENT","description":"W."}},"required":[],"type":"object"}`,
			map[string]string{`{}`: "it needs --what", `{"fast":true}`: `{"fast":true}`}},
		"{\n// F.\nfast?: bool\n// W.\nwhat!: string\nif fast {what: \"x\"}}": {
			`{"additionalProperties":false,"properties":{"fast":{"$comment":"DEPENDENT","default":false,"description":"F."},"what":{"$comment":"DEPENDENT","description":"W."}},"required":[],"type":"object"}`,
			map[string]string{`{"fast":true}`: "it needs --what", `{"fast":true,"what":"x"}`: `{"fast":true,"what":"x"}`}},
		"{\n// F.\nfrom?: *to | string\n// T.\nto?: string\n// N.\nnames?: *others | [...string]\n// O.\nothers?: list.MaxItems(2) & [...string]}": {
			`{"additionalProperties":false,"properties":{"from":{"$comment":"DEPENDENT","description":"F."},"to":{"$comment":"DEPENDENT","description":"T."},"names":{"$comment":"DEPENDENT","description":"N."},"others":{"$comment":"DEPENDENT","description":"O."}},"required":[],"type":"object"}`,
			map[string]string{`{"to":"a"}`: `{"from":"a","to":"a"}`, `{"to":"a","from":"b"}`: `{"from":"b","to":"a"}`}},
		"{\n// T.\nto!: string\n// O.\none?: #Form | #Low}": {
			`{"$defs":{"Form":{"enum":["x","y"]},"Low":{"pattern":"^[a-z]+$","type":"string"}},"additionalProperties":false,"properties":{"to":{"type":"string","description":"T."},"one":{"anyOf":[{"$ref":"#/$defs/Form"},{"$ref":"#/$defs/Low"}],"default":"x","description":"O."}},"required":["to"],"type":"object"}`,
			map[string]string{`{"to":"ab"}`: `{"to":"ab","one":"x"}`, `{"to":"ab","one":"b"}`: `{"to":"ab","one":"b"}`}},
		"{\n// A.\na?: string\n// B.\nb?: {a: \"x\" | \"y\"}.a}": {
			`{"additionalProperties":false,"properties":{"a":{"type":"string","description":"A."},"b":{"type":"string","description":"B."}},"required":[],"type":"object"}`,
			map[string]string{`{"a":"p","b":"y"}`: `{"a":"p","b":"y"}`, `{"b":"p"}`: `b: "p" is not what it takes`}},
		"{\n// N.\nneed!: [...string]\n// S.\nsome: [...string]}": {
			`{"additionalProperties":false,"properties":{"need":{"type":"array","items":{"type":"string"},"description":"N."},"some":{"type":"array","items":{"type":"string"},"default":[],"description":"S."}},"required":["need"],"type":"object"}`,
			map[string]string{`{"need":["a"]}`: `{"need":["a"],"some":[]}`, `{}`: "it needs --need"}},
		"{\n// F.\nfrom: *to | string\n// T.\nto?: string}": {
			`{"additionalProperties":false,"properties":{"from":{"$comment":"DEPENDENT","description":"F."},"to":{"$comment":"DEPENDENT","description":"T."}},"required":[],"type":"object"}`,
			map[string]string{`{}`: "it needs --from", `{"to":"a"}`: `{"from":"a","to":"a"}`}},
		"{\n// C.\ncount!: #Count\n// S.\nsome?: [string, ...string]}": {
			`{"$defs":{"Count":{"type":"integer","minimum":1}},"additionalProperties":false,"properties":{"count":{"$ref":"#/$defs/Count","description":"C."},"some":{"type":"array","items":{"type":"string"},"prefixItems":[{"type":"string"}],"minItems":1,"description":"S."}},"required":["count"],"type":"object"}`,
			map[string]string{`{"count":0}`: "count: 0 is not what it takes", `{"count":1,"some":[]}`: "--some: a list of these 0 is not what it takes, [string, ...string]"}},
	} {
		definition, err := defined(t, fmt.Sprintf(form, argument))
		if err != nil {
			t.Errorf("%s: %v", argument, err)
			continue
		}
		report := definition.calls()[0].report()
		if says := report.Argument["$schema"]; says != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s: a schema of %v", argument, says)
		}
		if says := report.Argument["$comment"]; says != "Charly checks the arguments by the definition of the command, which can have a rule that JSON Schema has no word for." {
			t.Errorf("%s: a schema with the comment %v", argument, says)
		}
		delete(report.Argument, "$schema")
		delete(report.Argument, "$comment")
		if got, err := json.Marshal(report.Argument); err != nil || !sameJSON(t, string(got), strings.ReplaceAll(c.schema, "DEPENDENT", dependentSays)) {
			t.Errorf("%s: %v, the schema\n%s\nwant\n%s", argument, err, got, c.schema)
		}
		if report.Deadline != "1500ms" {
			t.Errorf("the deadline is %s", report.Deadline)
		}
		for sent, want := range c.sent {
			var config spec.Opaque
			if err := decodeExact([]byte(sent), &config); err != nil {
				t.Fatal(err)
			}
			call, err := definition.started(config)
			if err != nil {
				if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), " or ") { // each takes one thing
					t.Errorf("%s of %s: %v, want %s", sent, argument, err, want)
				}
				continue
			}
			if err := bySchema(t, report.Argument, sent); err != nil {
				t.Errorf("%s: its schema refuses %s: %v", argument, sent, err)
			}
			if got, err := json.Marshal(call.Config); err != nil || want[0] != '{' || !sameJSON(t, string(got), want) {
				t.Errorf("%s of %s: %s, %v, want %s", sent, argument, got, err, want)
			}
		}
	}
}

// TestNoSchemaRefusesWhatCoreTakes: types of each sort, alone, in a list, and beside a list with a rule, against values
// of each sort.
func TestNoSchemaRefusesWhatCoreTakes(t *testing.T) {
	t.Parallel()
	var arguments strings.Builder
	for i, of := range []string{"string", "int", "float", "number", "uint8", `"a"`, "3", `=~"^a"`, `!=""`, `>"a"`, ">=1", "!=3", "string & net.IPv4", `string & strings.HasPrefix("a")`, "strings.MinRunes(2)",
		"string & #Any", "#S", "#L", "#U", "#E", "schema.#Name", "schema.#Ref", "[...string]", "[...int]", "[string, ...string]", "[string, int]", `list.Contains("a") & [...string]`, "list.UniqueItems() & [...string]", "string | int", "string | [...string]"} {
		fmt.Fprintf(&arguments, "// A.\na%d?: %s\n// O.\no%d?: (%s) | [...string] & list.MinItems(1)\n", i, of, i, of)
		if !strings.Contains(of, "[") && of != "#L" && of != "#U" { // a list of lists is none that words can be
			fmt.Fprintf(&arguments, "// L.\nl%d?: [...(%s)]\n// M.\nm%d?: [...(%s)] & list.MaxItems(1)\n", i, of, i, of)
		}
	}
	definition, err := defined(t, "// X.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({\n"+arguments.String()+"})}\n#Any: _\n#S: =~\"^a\"\n#L: [...string] & list.MinItems(1)\n#U: string | [...string]\n#E: *\"x\" | \"y\"\n")
	if err != nil {
		t.Fatal(err)
	}
	row, taken := definition.calls()[0], 0
	schema := schemaOf(t, row.Schema)
	for _, a := range row.Fields {
		for _, value := range []string{`"a"`, `"b"`, `"x"`, `""`, `"ab"`, `"1.2.3.4"`, "3", "4", "1.5", "-1", "300", "true", "null", "[]", `["a"]`, `["b","a"]`, `["a",3]`, `["a","a"]`, "[1]", "[1,2]", `[["a"]]`} {
			var sent any
			if err := decodeExact([]byte(value), &sent); err != nil {
				t.Fatal(err)
			}
			if _, err := a.value(sentValue(sent)); err != nil {
				continue
			}
			taken++
			if err := schema.FillPath(cue.MakePath(cue.Str(a.Name)), cuecontext.New().CompileString(value)).Validate(cue.Concrete(true)); err != nil {
				t.Errorf("%v takes %s, and its schema does not: %v", a.Type, value, err)
			}
		}
	}
	if taken < len(row.Fields) {
		t.Errorf("the %d arguments take %d values", len(row.Fields), taken)
	}
}

// TestTheOthersDependOnTheBools: a bool is read before them, wherever it stands in the line and in the definition.
func TestTheOthersDependOnTheBools(t *testing.T) {
	definition, err := defined(t, "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close({\n// P.\nport?: string | int\n// F.\nfast?: bool\nif fast {port?: int}})}\n")
	if err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]string{"--port 80 --fast": `{"fast":true,"port":80}`, "--port 80": `{"fast":false,"port":"80"}`} {
		call, err := definition.read(strings.Fields(line))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := json.Marshal(call.Config); err != nil || !sameJSON(t, string(got), want) {
			t.Errorf("%s: %s, %v, want %s", line, got, err, want)
		}
	}
}

// TestACommandNobodyDescribedHasAnEntry: a definition that is a list `args` may say nothing.
func TestACommandNobodyDescribedHasAnEntry(t *testing.T) {
	plugin := servingPlugin{Key: "plugin-x", Tree: filesOf(withCommands("#XSubcommand: {args!: [...string]}\n", ""))}
	reports, err := commandReports(t.Context(), map[string]commandServing{"x": {Plugin: plugin}})
	if err != nil || len(reports) != 1 {
		t.Fatalf("%v, %v", reports, err)
	}
	if err := climodel.ValidateGenerated("#CommandReport", reports[0]); err != nil || reports[0].Summary != "x, a command of a plugin" {
		t.Errorf("%+v, %v", reports[0], err)
	}
}

// TestWordsOfATypeOfTheContract: a list `args` can name a definition of the contract, and has no other argument.
func TestWordsOfATypeOfTheContract(t *testing.T) {
	definition, err := defined(t, "#XSubcommand: {args!: [...schema.#Name]}\n")
	if err != nil {
		t.Fatal(err)
	}
	for sent, want := range map[string]string{`{"args":["a"]}`: "", `{"args":["B"]}`: `args: "B" is not what it takes`, `{"args":["a"],"b":"c"}`: "it has no argument b", `{}`: "it needs <args>..."} {
		var config spec.Opaque
		if err := decodeExact([]byte(sent), &config); err != nil {
			t.Fatal(err)
		}
		if _, err := definition.started(config); fmt.Sprint(err) != "<nil>" && want == "" || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", sent, err, want)
		}
	}
}

// started sends one `run` of a command and gives what came back: the output, and the exit status or the error.
func started(t *testing.T, client pb.CharlyClient, made exec.CallHeader, key, request string, frames ...string) (string, error) {
	t.Helper()
	made.Key = key
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	stream, err := client.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&pb.TerminalFrame{InputJson: []byte(request), HeaderJson: header, CallId: made.CallID}); err != nil {
		t.Fatal(err)
	}
	for _, frame := range frames {
		_ = stream.Send(&pb.TerminalFrame{StreamJson: []byte(frame)}) // the answer says why it could not
	}
	_ = stream.CloseSend()
	var out strings.Builder
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return out.String(), nil
		}
		if err != nil {
			return out.String(), err
		}
		out.Write(frame.GetStreamJson())
	}
}

// TestACommandStartsAnother (D-PROTO-25): it runs as one that is typed, for the plugin that serves it, with its defaults
// and the root of the call's project; what it says and its status come back, and what is sent reaches it.
func TestACommandStartsAnother(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	var first *pb.TerminalFrame
	var got []string
	running(t, "github.com/opencharly/plugin-x@b0", overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		var err error
		if first, err = stream.Recv(); err != nil {
			return err
		}
		got = nil
		for {
			frame, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			got = append(got, string(frame.GetStreamJson()))
		}
		for _, arm := range []string{`{"chunk":{"stream":"stdout","data":"b3V0"}}`, `{"chunk":{"stream":"stderr","data":"ZXJy"}}`, `{"exit":{"exit_status":3}}`} {
			if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(arm)}); err != nil {
				return err
			}
		}
		return nil
	}}), "subcommand:x", "run")
	out, err := started(t, client, made, "subcommand:x", `{"config":{"what":"web","near":9007199254740993},"directory":"`+dir+`/sub","format":"json"}`,
		`{"resize":{"height":24,"width":80}}`, `{"chunk":{"stream":"stdin","data":"aW4="}}`, `{"resize":{"height":50,"width":132}}`)
	if err != nil || out != `{"chunk":{"stream":"stdout","data":"b3V0"}}{"chunk":{"stream":"stderr","data":"ZXJy"}}{"exit":{"exit_status":3}}` {
		t.Errorf("%s, %v", out, err)
	}
	want := `{"config":{"loud":false,"near":9007199254740993,"what":"web"},"directory":"` + dir + `/sub","repo_root":"` + dir + `","format":"json"}`
	if !sameJSON(t, string(first.GetInputJson()), want) {
		t.Errorf("the command got %s\nwant %s", first.GetInputJson(), want)
	}
	if !slices.Contains(got, `{"resize":{"height":24,"width":80}}`) || !slices.Contains(got, `{"chunk":{"stream":"stdin","data":"aW4="}}`) || !slices.Contains(got, `{"resize":{"height":50,"width":132}}`) {
		t.Errorf("what was sent to it: %s", got)
	}
	var header spec.CallHeader
	if err := json.Unmarshal(first.GetHeaderJson(), &header); err != nil || header.Key != "subcommand:x" || string(header.CallID) == made.CallID {
		t.Errorf("its call: %s, %v", first.GetHeaderJson(), err)
	}
}

// TestACallerSendsOnlyInput: a frame that only a command sends ends the command, which waits for more.
func TestACallerSendsOnlyInput(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	running(t, "github.com/opencharly/plugin-x@b0", overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		<-stream.Context().Done()
		return stream.Context().Err()
	}}), "subcommand:old", "run")
	for _, frame := range []string{
		`{"exit":{"exit_status":0}}`, `{"chunk":{"stream":"stdout","data":"c2VjcmV0"}}`, `{}`, `no JSON`, `{"chunk":{"stream":"stdin","data":"c2VjcmV0!"}}`,
		`{"resize":{"height":24,"width":80},"chunk":{"stream":"stdin","data":"c2VjcmV0"}}`, `{"resize":null,"chunk":{"stream":"stdin","data":"c2VjcmV0"}}`,
		`{"chunk":{"stream":"stdin","data":"c2VjcmV0"},"later":1}`, `{"chunk":{"stream":"stdin","data":"c2VjcmV0","later":1}}`, `{"resize":{"height":24}}`,
	} {
		_, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`, frame)
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "#Stream: ") || frame == `no JSON` && strings.Contains(err.Error(), "a caller sends") || strings.Contains(err.Error(), "c2VjcmV0") {
			t.Errorf("%s: %v", frame, err)
		}
	}
	// The first message says that there is no terminal (D-PROTO-26).
	if _, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`,
		`{"chunk":{"stream":"stdin","data":""}}`, `{"resize":{"height":24,"width":80}}`); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "the caller has no terminal") {
		t.Errorf("a size after a first message without one: %v", err)
	}
	made.Key = "subcommand:x.old"
	stream, err := client.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{`{"config":{"args":[]},"directory":"` + dir + `"}`, ""} { // the second is a header alone
		header, err := json.Marshal(made)
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(&pb.TerminalFrame{InputJson: []byte(input), HeaderJson: header, CallId: made.CallID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stream.Recv(); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "a frame after the first carries one stream arm") {
		t.Errorf("a second header: %v", err)
	}
}

// TestACallerWithoutATerminalSendsInput: each chunk after the first message, which says that there is no terminal.
func TestACallerWithoutATerminalSendsInput(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	running(t, "github.com/opencharly/plugin-x@b0", overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		for {
			frame, err := stream.Recv()
			if err != nil {
				return err
			}
			if string(frame.GetStreamJson()) == `{"chunk":{"stream":"stdin","data":"aW4="}}` {
				return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":3}}`)})
			}
		}
	}}), "subcommand:old", "run")
	out, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`,
		`{"chunk":{"stream":"stdin","data":""}}`, `{"chunk":{"stream":"stdin","data":"aW4="}}`)
	if err != nil || out != `{"exit":{"exit_status":3}}` {
		t.Errorf("%s, %v", out, err)
	}
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	compact := func(text string) string {
		var value any
		if err := decodeExact([]byte(text), &value); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	return compact(a) == compact(b)
}

// TestACommandIsStartedByNameAndPath: a subcommand is named by the one field of its `config`.
func TestACommandIsStartedByNameAndPath(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	other := made
	other.CallID = otherCall
	plugin := &recordingCommand{}
	serves := &pluginInstance{client: overSocket(t, plugin), methods: map[spec.Key][]spec.Word{"subcommand:part": {"run"}, "subcommand:old": {"run"}, "subcommand:x": {"run"}}}
	runs(t, "github.com/opencharly/plugin-x@b0", serves)
	for _, c := range []struct {
		made         exec.CallHeader
		key, request string
		config       string
		code         codes.Code
		err          string
	}{
		{made: made, key: "subcommand:x.part", request: `{"add":{"name":["a","--b"]}}`, config: `{"add":{"name":["a","--b"]}}`},
		{made: made, key: "subcommand:x.part", request: `{"list":{}}`, config: `{"list":{}}`},
		{made: made, key: "subcommand:x.old", request: `{"args":["a"]}`, config: `{"args":["a"]}`},
		{made: made, key: "subcommand:x.part", request: `{"add":{"name":[]},"list":{}}`, code: codes.InvalidArgument, err: `not ["add" "list"]`},
		{made: made, key: "subcommand:x.part", request: `{}`, code: codes.InvalidArgument, err: "named after a subcommand"},
		{made: made, key: "subcommand:x.part", request: `{"drop":{}}`, code: codes.InvalidArgument, err: `not ["drop"]`},
		{made: made, key: "subcommand:x.part", request: `{"list":7}`, code: codes.InvalidArgument, err: `"list" are no struct`},
		{made: made, key: "subcommand:x.old", request: `{}`, code: codes.InvalidArgument, err: "it needs"},
		{made: made, key: "subcommand:x", request: `{}`, code: codes.InvalidArgument, err: "it needs <what>"},
		{made: made, key: "subcommand:x", request: `{"what":"web","far":1}`, code: codes.InvalidArgument, err: "it has no argument far"},
		{made: made, key: "subcommand:x", request: `{"what":"web","near":"by"}`, code: codes.InvalidArgument, err: "near"},
		{made: made, key: "subcommand:y", request: `{}`, code: codes.NotFound, err: `no plugin serves the command "y"$`},
		{made: made, key: "verb:x", request: `{}`, code: codes.InvalidArgument, err: "verb:x is the key of no command"},
		{made: other, key: "subcommand:x.part", request: `{"list":{}}`, code: codes.InvalidArgument, err: "does not serve"},
	} {
		before := plugin.runs.Load()
		out, err := started(t, client, c.made, c.key, `{"config":`+c.request+`,"directory":"`+dir+`"}`)
		if status.Code(err) != c.code || c.err != "" && !strings.Contains(err.Error()+"$", c.err) {
			t.Errorf("%s %s: %v, want %s %q", c.key, c.request, err, c.code, c.err)
		}
		if ran := plugin.runs.Load() - before; (ran == 1) != (c.code == codes.OK) {
			t.Errorf("%s %s: it ran %d times", c.key, c.request, ran)
		}
		if c.code != codes.OK {
			continue
		}
		if out != `{"exit":{"exit_status":0}}` {
			t.Errorf("%s %s: it said %s", c.key, c.request, out)
		}
		var in struct{ Config json.RawMessage }
		if err := json.Unmarshal(plugin.first.Load().GetInputJson(), &in); err != nil || !sameJSON(t, string(in.Config), c.config) {
			t.Errorf("%s %s: it got %s, %v", c.key, c.request, in.Config, err)
		}
	}
	for _, name := range []string{"/gone", "/charly.yml"} { // the second is a file
		if _, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+name+`"}`); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), name+" is no directory") {
			t.Errorf("a directory that is none: %v", err)
		}
	}
	for what, request := range map[string]string{
		"a request without a directory":               `{"config":{"args":[]}}`,
		"a directory that depends on where core runs": `{"config":{"args":[]},"directory":"."}`,
		"a form that no command prints":               `{"config":{"args":[]},"directory":"` + dir + `","format":"xml"}`,
	} {
		if _, err := started(t, client, made, "subcommand:x.old", request); status.Code(err) != codes.InvalidArgument || strings.Contains(err.Error(), "of plugin") {
			t.Errorf("%s: %v, want an error of the one who asked", what, err)
		}
	}
}

// TestAStartedCommandEndsWithTheCallThatAskedForIt (D-PROTO-8): its own deadline is later.
func TestAStartedCommandEndsWithTheCallThatAskedForIt(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	ended := make(chan struct{})
	call, over := context.WithCancel(t.Context())
	defer over()
	running(t, "github.com/opencharly/plugin-x@b0", overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		over() // the call that asked ends while the command runs
		<-stream.Context().Done()
		close(ended)
		return stream.Context().Err()
	}}), "subcommand:old", "run")
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Context: call})
	if _, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`); status.Code(err) != codes.Canceled {
		t.Errorf("%v, want the end of the call that asked", err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("the command went on")
	}
}

// TestARunWithoutARequestIsRefused: the caller ends its stream, and says nothing.
func TestARunWithoutARequestIsRefused(t *testing.T) {
	client, _, _ := askingForCommands(t)
	stream, err := client.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "run: the stream ended before its first frame") {
		t.Errorf("%v", err)
	}
}

// TestNoCommandIsThereWithoutTheBuiltInPlugins: neither the project nor they can be read.
func TestNoCommandIsThereWithoutTheBuiltInPlugins(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	brokenProject() // askingForCommands puts it back
	builtinPlugins = []builtinPlugin{builtinCommand("y")}
	builtinPlugins[0].Tree = filesOf(map[string]string{"charly.yml": "y: [\n"})
	made, _ := exec.CallHeaderFromContext(ctx)
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header}); err == nil || !strings.Contains(err.Error(), "plugin-y") {
		t.Errorf("command: %s, %v", answer.GetGet(), err)
	}
	if _, err := started(t, client, made, "subcommand:y", `{"config":{},"directory":"`+dir+`"}`); err == nil || !strings.Contains(err.Error(), "plugin-y") {
		t.Errorf("run: %v", err)
	}
}

// TestTheReportsAreInOrder: by namespace, word and path, which is not the order of the words as they are typed.
func TestTheReportsAreInOrder(t *testing.T) {
	served := map[string]commandServing{}
	for _, word := range []string{"b", "a.z", "a.y", "a"} {
		name := strings.ToUpper(word[strings.LastIndexByte(word, '.')+1:])
		served[word] = commandServing{Plugin: servingPlugin{Key: "plugin-x", Tree: filesOf(withCommands(
			"// It.\n#"+name+"Subcommand: schema.#CommandTable & {\n// Z.\nz: {deadline: \"1m\", argument: close({})}\n// C.\nc: {deadline: \"1m\", argument: close({})}\n}\n", ""))}}
	}
	reports, err := commandReports(t.Context(), served)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(reports))
	for _, r := range reports {
		got = append(got, fmt.Sprintf("%s|%s|%s", r.Namespace, r.Word, r.Path))
	}
	if want := []string{"|a|c", "|a|z", "|b|c", "|b|z", "a|y|c", "a|y|z", "a|z|c", "a|z|z"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// TestTheListOfCommandsEndsWithItsCall: what is left of the commands is not read then, and the answer says why.
func TestTheListOfCommandsEndsWithItsCall(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	served := map[string]commandServing{"y": {Err: errors.New("it was read")}}
	if reports, err := commandReports(ctx, served); !errors.Is(err, context.Canceled) {
		t.Errorf("%v, %v", reports, err)
	}
}

// TestTheSchemaRefusesNothingThatCoreTakes where one argument refers to another: in its type, its default, a condition, or
// something between the two.
func TestTheSchemaRefusesNothingThatCoreTakes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ arguments, byDefault, sent string }{
		{`a?: string;b?: [...a]`, ``, `{"a":"x","b":["x"]}`},
		{`a?: string;b?: a | [...string]`, ``, `{"a":"x","b":"x"}`},
		{`a?: string;b?: a | bool`, `false`, `{"a":"x","b":"x"}`},
		{`a?: string;b: *a | string`, ``, `{"a":"x"}`},
		{`n: *3 | int;b: *n | int`, `3`, `{"n":7}`},
		{`mode: *"slow" | "fast";b: string;if mode == "slow" {b: "1" | "2"};if mode == "fast" {b: "8" | "9"}`, ``, `{"mode":"fast","b":"8"}`},
		{`mode: *"slow" | "fast";b: string;if mode == "fast" {b: *"z" | string}`, ``, `{"mode":"fast"}`},
		{`k?: bool;b!: string;if k {b: *"z" | string}`, ``, `{"k":true}`},
		{`k?: bool;b: *"on" | "off";if !k {b: "off"}`, `off`, `{"k":true,"b":"on"}`},
		{`c: *2 | int;_most: c;b?: [...string] & list.MaxItems(_most)`, ``, `{"c":3,"b":["y","y","y"]}`},
		{`a: *"p" | string;b?: {z: a + "s"}.z`, ``, `{"a":"x","b":"xs"}`},
		{`a?: string;let X = a;b?: X | int`, ``, `{"a":"x","b":"x"}`},
		{`a~X: *"p" | string;b?: [...X]`, ``, `{"a":"x","b":["x"]}`},
		{`a: *"p" | string;b?: self.a | int`, ``, `{"a":"x","b":"x"}`},
		{`b?: string;for v in ["1"] {b?: v}`, ``, `{"b":"1"}`},
		{`b?: or([for v in ["1"] {v | int}])`, ``, `{"b":"1"}`},
		{`k?: bool;b?: string;if !k {error("give k")}`, ``, `{"k":true,"b":"1"}`},
		{`a?: *"p" | string;b: *"q" | string;c?: string;if a == "p" {error("say a")}`, ``, `{"a":"x","b":"1"}`},
	} {
		lines := strings.ReplaceAll(c.arguments, ";", "\n// Is.\n")
		definition, err := defined(t, "#Is: {\n// Is.\n"+lines+"\n}\n// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close(#Is)}\n")
		if err != nil {
			t.Errorf("%s: %v", c.arguments, err)
			continue
		}
		report := definition.calls()[0].report()
		b := report.Argument["properties"].(map[string]any)["b"].(map[string]any)
		if b["$comment"] != dependentSays {
			t.Errorf("%s: b is %v", c.arguments, b)
		}
		if byDefault, there := b["default"]; there != (c.byDefault != "") || there && strings.Trim(fmt.Sprint(byDefault), `"`) != c.byDefault {
			t.Errorf("%s: the default %v, want %q", c.arguments, byDefault, c.byDefault)
		}
		var config spec.Opaque
		if err := decodeExact([]byte(c.sent), &config); err != nil {
			t.Fatal(err)
		}
		if _, err := definition.started(config); err != nil {
			t.Errorf("%s: core refuses %s: %v", c.arguments, c.sent, err)
		}
		if err := bySchema(t, report.Argument, c.sent); err != nil {
			t.Errorf("%s: its schema refuses %s: %v", c.arguments, c.sent, err)
		}
	}
}

// TestArgumentsOfTheContractDependOnEachOtherToo: the condition stands in the contract, where `mode` says whether there is a
// `bridge`.
func TestArgumentsOfTheContractDependOnEachOtherToo(t *testing.T) {
	definition, err := defined(t, "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: close(schema.#VmNetwork & {\n// Mo.\nmodel?: _\n// M.\nmode: _\n// B.\nbridge?: _\n// A.\nmac?: _\n})}\n")
	if err != nil {
		t.Fatal(err)
	}
	report := definition.calls()[0].report()
	if bridge := report.Argument["properties"].(map[string]any)["bridge"].(map[string]any); bridge["$comment"] != dependentSays {
		t.Errorf("%v", bridge)
	}
}

// TestANameThatIsComputedCountsAsAReference: the export has "b"? for "\(a)"?, with the default of `a` in it.
func TestANameThatIsComputedCountsAsAReference(t *testing.T) {
	definition, err := defined(t, "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: #W}\n#W: {\n// A.\na: *\"b\" | \"c\"\n// B.\nb?: string\n// C.\nc?: string\n\"\\(a)\"?: \"1\"\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	report := definition.calls()[0].report()
	if err := bySchema(t, report.Argument, `{"a":"c","b":"2"}`); err != nil {
		t.Errorf("%v: %v", report.Argument, err)
	}
}

// TestWordsWithADefaultNeedNotBeGiven: a list `args` that core fills in.
func TestWordsWithADefaultNeedNotBeGiven(t *testing.T) {
	definition, err := defined(t, "// It.\n#XSubcommand: {args: *[\"q\"] | [...string]}\n")
	if err != nil {
		t.Fatal(err)
	}
	report := definition.calls()[0].report()
	if required := report.Argument["required"].([]string); len(required) > 0 {
		t.Errorf("%v has to be given", required)
	}
}

// bySchema checks a JSON value by a JSON Schema. To JSON Schema 4.0 is an integer, and to CUE it is none, so CUE gets it as 4.
func bySchema(t *testing.T, schema spec.Opaque, value string) error {
	t.Helper()
	var sent any
	if err := json.Unmarshal([]byte(value), &sent); err != nil {
		t.Fatal(err)
	}
	whole, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	return schemaOf(t, schema).Unify(cuecontext.New().CompileBytes(whole)).Validate(cue.Concrete(true))
}

// schemaOf is a JSON Schema as a value that holds what it is unified with to it.
func schemaOf(t *testing.T, schema spec.Opaque) cue.Value {
	t.Helper()
	data, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	ctx := cuecontext.New()
	file, err := jsonschema.Extract(ctx.CompileBytes(data), &jsonschema.Config{DefaultVersion: jsonschema.VersionDraft2020_12})
	if err != nil {
		t.Fatal(err)
	}
	return ctx.BuildFile(file)
}

// TestWordsAreDescribedByTheirComment: the list "args" of a definition without a form, held to each of its rules.
func TestWordsAreDescribedByTheirComment(t *testing.T) {
	definition, err := defined(t, "#XSubcommand: {\n// The words.\nargs!: list.IsSorted(list.Ascending) & [...string]\ndeadline: \"3m\"\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	report := definition.calls()[0].report()
	args := report.Argument["properties"].(map[string]any)["args"].(map[string]any)
	if args["description"] != "The words." || args["type"] != "array" || report.Deadline != "3m" {
		t.Errorf("%v", args)
	}
	if byDefault, there := args["default"]; there || !slices.Equal(report.Argument["required"].([]string), []string{"args"}) {
		t.Errorf("args has to be given, and has the default %v", byDefault)
	}
}

// TestADurationHasOneUnit: the largest that leaves no fraction, as #Duration writes it.
func TestADurationHasOneUnit(t *testing.T) {
	for want, d := range map[string]time.Duration{"2h": 2 * time.Hour, "90m": 90 * time.Minute, "30s": 30 * time.Second, "90s": 90 * time.Second, "1500ms": 1500 * time.Millisecond} {
		if got := durationText(d); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// TestARequestThatIsNoJSONIsRefused: what is wrong with it is said, and not what follows from that.
func TestARequestThatIsNoJSONIsRefused(t *testing.T) {
	if err := startCommand(t.Context(), "subcommand:y", []byte(`no JSON`)); err == nil || !strings.Contains(err.Error(), "run: invalid character") {
		t.Errorf("with a request that is no JSON: %v", err)
	}
}

// TestCharlyWithoutAnyCommandEnds: neither the project nor the built-in plugins can be read, which it says; its own
// command is there otherwise. The program is a process of its own, because its end is that of all plugins.
func TestCharlyWithoutAnyCommandEnds(t *testing.T) {
	const asProgram = "TEST_CHARLY_WITH"
	if plugins := os.Getenv(asProgram); plugins != "" {
		askingForCommands(t)
		if plugins == "broken" {
			brokenProject()
			builtinPlugins = []builtinPlugin{builtinCommand("y")}
			builtinPlugins[0].Tree = filesOf(map[string]string{"charly.yml": "y: [\n"})
		}
		BuildCalVer = "2026.154.0943"
		os.Args = []string{"charly", "version"}
		os.Exit(run())
	}
	for plugins, want := range map[string]struct {
		status int
		says   []string
	}{
		"whole":  {0, []string{"2026.154.0943\n"}},
		"broken": {1, []string{"it is broken", "\ncharly: ", "plugin-y"}},
	} {
		program := osexec.Command(os.Args[0], "-test.run=^TestCharlyWithoutAnyCommandEnds$")
		program.Env = append(os.Environ(), asProgram+"="+plugins, "TMPDIR="+t.TempDir()) // it ends without a cleanup
		said, err := program.CombinedOutput()
		if program.ProcessState.ExitCode() != want.status {
			t.Errorf("%s: %v: %s", plugins, err, said)
		}
		for _, text := range want.says {
			if !strings.Contains(string(said), text) {
				t.Errorf("%s: %q is not in %s", plugins, text, said)
			}
		}
	}
}

// lookingCommand is a command that asks core, in its own call, for all that depends on its project.
type lookingCommand struct {
	pb.UnimplementedCharlyServer
	core   pb.CharlyClient
	input  spec.RunInput
	header spec.CallHeader
	saw    []string
}

func (p *lookingCommand) Run(stream pb.Charly_RunServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	p.input, p.header, p.saw = spec.RunInput{}, spec.CallHeader{}, nil
	if err := errors.Join(json.Unmarshal(first.GetInputJson(), &p.input), json.Unmarshal(first.GetHeaderJson(), &p.header)); err != nil {
		return err
	}
	for _, key := range []string{`{"document":{}}`, `{"command":{}}`, `{"node":{"kind":["candy"]}}`} {
		var value spec.StoreValueWire
		answer, err := p.core.Get(stream.Context(), &pb.GetInput{Get: []byte(key), HeaderJson: first.GetHeaderJson()})
		if err != nil {
			why := status.Code(err).String()
			if said, ok := errors.AsType[*callerror.Error](callerror.Received(err, nil)); ok && len(said.Said.Diagnostic) == 1 {
				why = said.Said.Diagnostic[0].Message
			}
			p.saw = append(p.saw, why)
			continue
		}
		if err := json.Unmarshal(answer.GetGet(), &value); err != nil {
			return err
		}
		if value.Document != nil {
			for _, d := range *value.Document {
				for _, n := range d.Node {
					p.saw = append(p.saw, "writes "+string(n.Name))
				}
			}
		}
		if value.Command != nil {
			for _, r := range *value.Command {
				p.saw = append(p.saw, "types "+string(r.Word))
			}
		}
		if value.Node != nil {
			for name := range *value.Node {
				p.saw = append(p.saw, "has "+name)
			}
		}
	}
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
}

// TestACommandRunsInTheProjectOfItsDirectory (D-PROTO-16, D-PROTO-25): like one typed there. Its commands, its `repo_root`
// and all that core answers it are of that project as it stands when the command starts, and not of the caller's.
func TestACommandRunsInTheProjectOfItsDirectory(t *testing.T) {
	t.Setenv("CHARLY_CONFIG_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	y := withCommands("#YSubcommand: {args!: [...string]}\n", "y:\n  module: example.com/y\n  provide: {subcommand: {y: {}}}\n")
	for name, data := range y {
		y[name] = strings.ReplaceAll(data, "example.com/commands", "example.com/y")
	}
	src := wordSource(t, map[string]map[string]string{"github.com/opencharly/plugin-y:v1": y})
	looks := builtinPlugin{Repo: "github.com/opencharly/plugin-look", Rev: "b0", Tag: "v0", Tree: filesOf(withCommands("#LookSubcommand: {args!: [...string]}\n", "look:\n  module: example.com/look\n  provide: {subcommand: {look: {}}}\n"))}
	readProject = func(_ context.Context, directory string) (*projectRegistry, error) { // askingForCommands puts it back
		local, err := localDocument()
		if err != nil {
			return nil, err
		}
		root, err := projectRoot(directory)
		if err != nil {
			return nil, err
		}
		return openProject(root, local, append(schemaBuiltins(), looks), src, nil)
	}
	const look = "github.com/opencharly/plugin-look@b0"
	command := &lookingCommand{core: overSocket(t, coreHostServerFor(look))}
	running(t, look, overSocket(t, command), "subcommand:look", "run")
	knowCaller(t, servingPlugin{Key: look, Provide: []spec.Key{"subcommand:look"}})
	pickyCandies(t)
	projects := writeTree(t, map[string]string{
		"one/charly.yml": "repo: acme/one\nfirst: {description: d}\n", "one/sub/readme": "",
		"two/charly.yml": "repo: acme/two\nplugin: {y: '@github.com/opencharly/plugin-y:v1'}\nsecond: {description: d}\n",
		"later/readme":   "",
	})
	digests := map[spec.Digest]string{}
	starts := func(at, root string, saw ...string) {
		t.Helper()
		if _, err := started(t, client, made, "subcommand:look", `{"config":{"args":[]},"directory":"`+filepath.Join(projects, at)+`"}`); err != nil {
			t.Errorf("%s: %v", at, err)
			return
		}
		if root != "" {
			root = filepath.Join(projects, root)
		}
		if string(command.input.Repo_root) != root || string(command.input.Directory) != filepath.Join(projects, at) || !slices.Equal(command.saw, saw) {
			t.Errorf("%s: root %q, directory %q, and it saw %q; want %q", at, command.input.Repo_root, command.input.Directory, command.saw, saw)
		}
		if was, ok := digests[command.header.Project]; ok && was != root {
			t.Errorf("%s: the call is of the project of %s", at, was)
		}
		digests[command.header.Project] = root
	}
	starts("one/sub", "one", "writes first", "types command", "types look", "has first")
	starts("two", "two", "writes second", "types command", "types look", "types y", "has second")
	starts("later", "", "FailedPrecondition", "types command", "types look", "outside a project: "+noProjectError{filepath.Join(projects, "later")}.Error())
	if err := os.WriteFile(filepath.Join(projects, "later", "charly.yml"), []byte("repo: acme/later\nthird: {description: d}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	starts("later", "later", "writes third", "types command", "types look", "has third")
	if err := os.WriteFile(filepath.Join(projects, "later", "charly.yml"), []byte("repo: acme/later\nfourth: {description: d}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	starts("later", "later", "writes fourth", "types command", "types look", "has fourth")
	if _, err := started(t, client, made, "subcommand:look", `{"config":{"args":[]},"directory":"`+filepath.Join(projects, "none")+`"}`); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a directory that is not there: %v", err)
	}
	own := &recordingCommand{}
	running(t, "github.com/opencharly/plugin-y@v1", overSocket(t, own), "subcommand:y", "run")
	for at, code := range map[string]codes.Code{"one": codes.NotFound, "two": codes.OK} {
		if _, err := started(t, client, made, "subcommand:y", `{"config":{"args":[]},"directory":"`+filepath.Join(projects, at)+`"}`); status.Code(err) != code {
			t.Errorf("the command that only the project two has, in %s: %v", at, err)
		}
	}
	if own.runs.Load() != 1 {
		t.Errorf("it ran %d times, want once", own.runs.Load())
	}
	if theProject.dir != dir || theProject.outcome.Load() != nil {
		t.Error("a started command changed the project of its caller")
	}
}

// TestTheCommandsAreThoseOfTheProjectOfTheCall (D-PROTO-25, D-PLUG-8): what an import declares is among them, and where
// both declare a plugin it is the project's own rev, in the list and when it starts.
func TestTheCommandsAreThoseOfTheProjectOfTheCall(t *testing.T) {
	client, ctx, _ := askingForCommands(t)
	serves := func(word, text string) map[string]string {
		return withCommands("// "+text+"\n#"+strings.ToUpper(word)+"Subcommand: {args!: [...string]}\n", word+":\n  module: example.com/"+word+"\n  provide: {subcommand: {"+word+": {}}}\n")
	}
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-y:v1": serves("y", "From the import."),
		"github.com/opencharly/plugin-z:v1": serves("z", "The rev of the import."),
		"github.com/opencharly/plugin-z:v2": serves("z", "The rev of the project."),
	})
	lib := writeTree(t, map[string]string{"charly.yml": "repo: acme/lib\nplugin: {y: '@github.com/opencharly/plugin-y:v1', z: '@github.com/opencharly/plugin-z:v1'}\n"})
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/shop\nimport: {lib: {path: " + lib + "}}\nplugin: {z: '@github.com/opencharly/plugin-z:v2'}\n"})
	t.Chdir(dir)
	project, err := openProject(dir, "", nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	readProject = func(context.Context, string) (*projectRegistry, error) { return project, nil } // askingForCommands puts it back
	theProject.dir, theProject.registered = dir, project
	made, _ := exec.CallHeaderFromContext(ctx)
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header})
	if err != nil {
		t.Fatal(err)
	}
	var value spec.StoreValueWire
	if err := json.Unmarshal(answer.GetGet(), &value); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(*value.Command))
	for _, r := range *value.Command {
		got = append(got, string(r.Word)+": "+string(r.Summary))
	}
	if want := []string{"y: From the import.", "z: The rev of the project."}; !slices.Equal(got, want) {
		t.Errorf("the commands are %q, want %q", got, want)
	}
	ran := map[string]*recordingCommand{"v1": {}, "v2": {}}
	for rev, plugin := range ran {
		running(t, "github.com/opencharly/plugin-z@"+rev, overSocket(t, plugin), "subcommand:z", "run")
	}
	if _, err := started(t, client, made, "subcommand:z", `{"config":{"args":[]},"directory":"`+dir+`"}`); err != nil || ran["v1"].runs.Load() != 0 || ran["v2"].runs.Load() != 1 {
		t.Errorf("%v, and z ran %d times at the rev of the import and %d at that of the project", err, ran["v1"].runs.Load(), ran["v2"].runs.Load())
	}
}
