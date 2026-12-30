package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/yamledit"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// shelves are the documents of a project whose kind shelf had `width` and `hold`, with what the newest release says.
var shelfOld, shelfNew = `#ShelfKind: {create: {width?: int, hold?: [...string], label_of?: schema.#Ref @ref(shelf), beside_of?: schema.#Ref @ref(shelf)}, admit: ["candy", "shelf"], beside: ["shelf"], top: ["create"]}` + "\n", "#ShelfKind: {create: {size?: {width?: int}}, admit: [], top: [\"create\"]}\n_text: schema.#Text\n"

func shelfPlugin(schema string) map[string]string {
	return map[string]string{
		"charly.yml":         "plugin-shelf:\n  module: example.com/shelf\n  provide: {kind: {shelf: {}}}\n",
		"cue.mod/module.cue": "module: \"example.com/shelf@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
		"schema/shelf.cue":   "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n" + schema,
	}
}

// migrationOf asks for the migration of a node of a project of these files, answered by answer, and gives what would
// be written, by document.
func migrationOf(t *testing.T, files map[string]string, identity string, answer func(spec.MigrateInput) (spec.MigrateOutput, error)) (map[string]string, spec.MigrateOutput, error) {
	t.Helper()
	src := wordSource(t, map[string]map[string]string{
		"github.com/opencharly/plugin-shelf:v1": shelfPlugin(shelfOld), "github.com/opencharly/plugin-shelf:latest": shelfPlugin(shelfNew),
	})
	dir := writeTree(t, files)
	r, unread, err := openWhatReads(dir, schemaBuiltins(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := asWritten(r, unread)
	if err != nil {
		t.Fatal(err)
	}
	at := p.at(spec.Ref(identity))
	if at < 0 {
		t.Fatalf("no node %s: %v", identity, p.Unread)
	}
	out, edited, err := p.migrated(t.Context(), p.Nodes[at], src, func(_ context.Context, s servingPlugin, method, kind string, of spec.Ref, in, out any) error {
		if want := "github.com/opencharly/plugin-shelf@latest"; kind == "shelf" && s.Key != want || method != opMigrate || string(of) != identity {
			t.Errorf("%s asks %s of %s about %s, want %s", identity, method, s.Key, of, want)
		}
		got, err := answer(in.(spec.MigrateInput))
		*out.(*spec.MigrateOutput) = got
		return err
	})
	written := map[string]string{}
	for _, d := range edited {
		name, err := filepath.Rel(r.Scopes[0].Project.Dir, d.File)
		if err != nil {
			t.Fatal(err)
		}
		if old, err := os.ReadFile(d.File); err != nil || contentDigest(old) != string(d.Read) {
			t.Errorf("%s was read as %s, error %v", name, d.Read, err)
		}
		written[name] = string(d.Data)
	}
	return written, out, err
}

const shelfHead = "repo: acme/shop\nplugin: {shelf: '@github.com/opencharly/plugin-shelf:v1'}\n"

// wide puts the width of a shelf where the new schema has it.
func wide(in spec.MigrateInput) (spec.MigrateOutput, error) {
	body := spec.Opaque{}
	for name, value := range in.Body {
		if name == "width" {
			name, value = "size", map[string]any{"width": value}
		}
		body[name] = value
	}
	return spec.MigrateOutput{Body: body, Change: []spec.Text{"width is size.width"}}, nil
}

// TestAMigrationIsWrittenIntoTheDocument (D-SCH-13): the kind gets what the author wrote, and only its answer changes.
func TestAMigrationIsWrittenIntoTheDocument(t *testing.T) {
	for _, c := range []struct{ name, of, doc, given, want string }{
		{"a field with its comments", "door", "door:\n    # The door's.\n    shelf:\n        # Measured.\n        width: 80 # in cm\n        hold: ['a'] # one\n",
			`{"hold":["a"],"width":80}`, "door:\n    # The door's.\n    shelf:\n        # Measured.\n        size:\n            width: 80 # in cm\n        hold: ['a'] # one\n"},
		{"a field that no schema has", "door", "door:\n    shelf:\n        width: 80\n        gone: x\n", `{"gone":"x","width":80}`, "door:\n    shelf:\n        size:\n            width: 80\n        gone: x\n"},
		{"a node in it, which another request is about", "door", "door:\n    shelf:\n        width: 80\n        top:\n            shelf: {width: 7} # small\n", `{"width":80}`,
			"door:\n    shelf:\n        size:\n            width: 80\n        top:\n            shelf: {width: 7} # small\n"},
		{"that node", "door.top", "door:\n    shelf:\n        width: 80\n        top:\n            shelf:\n                width: 7 # small\n", `{"width":7}`,
			"door:\n    shelf:\n        width: 80\n        top:\n            shelf:\n                size:\n                    width: 7 # small\n"},
		{"a mapping that no schema has, which can be a candy", "door", "door:\n    shelf:\n        width: 80\n        gone: {x: 1} # so\n", `{"gone":{"x":1},"width":80}`, "door:\n    shelf:\n        size:\n            width: 80\n        gone: {x: 1} # so\n"},
		{"a node after one in the same line", "door.top", "door: {shelf: {width: 80, top: {shelf: {width: 7}}}}\n", `{"width":7}`, "door: {shelf: {width: 80, top: {shelf: {size: {width: 7}}}}}\n"},
		{"a node with another one before its kind", "door", "door:\n    near: {shelf: {width: 7}}\n    shelf:\n        width: 80\n", `{"width":80}`, "door:\n    near: {shelf: {width: 7}}\n    shelf:\n        size:\n            width: 80\n"},
		{"a node that names itself", "door", "door:\n    shelf:\n        width: 80\n        beside_of: door\n", `{"beside_of":"door","width":80}`, "door:\n    shelf:\n        size:\n            width: 80\n        beside_of: door\n"},
		{"nothing to change", "door", "door: {shelf: {hold: [a]}}\n", `{"hold":["a"]}`, ""},
		{"a node beside one that no schema takes", "door", "other: {shelf: {width: wide}}\ndoor:\n    shelf:\n        width: 80\n", `{"width":80}`, "other: {shelf: {width: wide}}\ndoor:\n    shelf:\n        size:\n            width: 80\n"},
		{"an alias of a value", "door", "other: {shelf: {width: &w 80}}\ndoor:\n    shelf:\n        width: *w\n", `{"width":80}`, "other: {shelf: {width: &w 80}}\ndoor:\n    shelf:\n        size:\n            width: *w\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			written, out, err := migrationOf(t, map[string]string{"charly.yml": shelfHead + c.doc}, c.of, func(in spec.MigrateInput) (spec.MigrateOutput, error) {
				if got := jsonOf(t, in.Body); got != c.given || in.Identity != spec.Ref(c.of) || len(in.Referrer) > 0 {
					t.Errorf("the kind gets %s of %s with %v, want %s", got, in.Identity, in.Referrer, c.given)
				}
				return wide(in)
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Change) != 1 {
				t.Errorf("changes: %q", out.Change)
			}
			if _, has := out.Body["top"]; has {
				t.Errorf("the answer has the node in it: %v", out.Body)
			}
			want := map[string]string{}
			if c.want != "" {
				want["charly.yml"] = shelfHead + c.want
			}
			if got := jsonOf(t, written); got != jsonOf(t, want) {
				t.Errorf("written:\n%s\nwant\n%s", got, jsonOf(t, want))
			}
		})
	}
}

// TestAMigrationTakesOverNodes (D-SCH-13): the kind gets each node that names this one, and those it takes over go, with
// their comments, which the answer names.
func TestAMigrationTakesOverNodes(t *testing.T) {
	files := map[string]string{
		"charly.yml":      shelfHead + "discover: [more]\ndoor:\n    shelf: {width: 1}\nnear: {shelf: {beside_of: door}}\n",
		"more/charly.yml": "# Read it.\nsign:\n    shelf: {width: 2, label_of: door}\nfar: {shelf: {width: 3}}\n",
	}
	var given string
	written, out, err := migrationOf(t, files, "door", func(in spec.MigrateInput) (spec.MigrateOutput, error) {
		given = jsonOf(t, in.Referrer)
		return spec.MigrateOutput{Body: in.Body, Absorb: []spec.Ref{"sign"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"identity":"near","kind":"shelf","body":{"beside_of":"door"},"reference":{"door":"door"}},{"identity":"sign","kind":"shelf","body":{"label_of":"door","width":2},"reference":{"door":"door"}}]`; given != want {
		t.Errorf("referrers:\n%s\nwant\n%s", given, want)
	}
	if want := map[string]string{"more/charly.yml": "far: {shelf: {width: 3}}\n"}; jsonOf(t, written) != jsonOf(t, want) {
		t.Errorf("written: %s, want %s", jsonOf(t, written), jsonOf(t, want))
	}
	if len(out.Change) != 1 || !strings.Contains(string(out.Change[0]), `more/charly.yml: the comment "# Read it."`) {
		t.Errorf("changes: %q", out.Change)
	}
}

// TestAMigrationTakesOverNodesThatNameEachOther: what goes with them is named by nothing that stays, and one of them may
// stand in another node.
func TestAMigrationTakesOverNodesThatNameEachOther(t *testing.T) {
	const doc = "door:\n    shelf: {beside_of: sign}\nsign: {shelf: {label_of: door, beside_of: far.in}}\nfar:\n    shelf:\n        width: 3\n        in: {shelf: {label_of: door, beside_of: sign}}\n"
	written, _, err := migrationOf(t, map[string]string{"charly.yml": shelfHead + doc}, "door", func(spec.MigrateInput) (spec.MigrateOutput, error) {
		return spec.MigrateOutput{Body: spec.Opaque{}, Absorb: []spec.Ref{"sign", "far.in"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := shelfHead + "door:\n    shelf: {}\nfar:\n    shelf:\n        width: 3\n"; written["charly.yml"] != want {
		t.Errorf("written:\n%s\nwant\n%s", written["charly.yml"], want)
	}
}

// TestAMigrationOfACandy: its body is the node itself, and what it needs of a type whose names are nodes is a reference.
func TestAMigrationOfACandy(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{})
	builtins := schemaBuiltins()
	dir := writeTree(t, map[string]string{"charly.yml": "tool: {description: d}\nuser:\n    description: d # said\n    require: [tool]\n    need: {harness: {aide: {}}}\n"})
	r, unread, err := openWhatReads(dir, builtins, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := asWritten(r, unread)
	if err != nil {
		t.Fatal(err)
	}
	n := p.Nodes[p.at("user")]
	if want := map[string]spec.Ref{"tool": "tool", "aide": "aide"}; !maps.Equal(n.Refs, want) {
		t.Errorf("user names %v, want %v", n.Refs, want)
	}
	data, err := yamledit.Edit(p.Scopes[0].Project.Files[0].Data, func(top *yaml.Node) error {
		meant := map[string]any{"user": map[string]any{}}
		err := n.write(top, meant, spec.Opaque{"description": "e", "require": []any{"tool"}})
		if got := jsonOf(t, meant); got != `{"user":{"description":"e","require":["tool"]}}` {
			t.Errorf("the document is to say %s", got)
		}
		return err
	})
	if want := "tool: {description: d}\nuser:\n    description: e # said\n    require: [tool]\n"; err != nil || string(data) != want {
		t.Errorf("%s, %v; want %s", data, err, want)
	}
}

// TestAMigrationReadsWhatItCan: a document beside the one of the node that is no YAML is no fault of the node.
func TestAMigrationReadsWhatItCan(t *testing.T) {
	written, _, err := migrationOf(t, map[string]string{"charly.yml": shelfHead + "discover: [more]\ndoor: {shelf: {width: 1}}\n", "more/charly.yml": "far: [\n"}, "door", wide)
	if err != nil || len(written) != 1 || !strings.Contains(written["charly.yml"], "door: {shelf: {size: {width: 1}}}") {
		t.Errorf("%v, %v", written, err)
	}
}

// TestAMigrationFindsItsNode (D-ROLE-9): in the project or else in the local document, and an error says what could not be read.
func TestAMigrationFindsItsNode(t *testing.T) {
	const near = "near: {description: d}\n"
	for _, c := range []struct{ name, project, local, want string }{
		{"outside a project", "", near, ""},
		{"in a project without it", "door: {description: d}\n", near, ""},
		{"on a host without a document", near, "", ""},
		{"nowhere", "door: {description: d}\n", "", "not_found: migrate of \"near\": it is no node of the call"},
		{"nowhere at all", "", "", "not_found: migrate of \"near\": it is no node of the call"},
		{"beside a local document that is no YAML", "door: {description: d}\n", "near: [\n", "unmet: migrate"},
		{"beside a project that is no YAML", "door: [\n", "door: {description: d}\n", "unmet: migrate"},
	} {
		t.Run(c.name, func(t *testing.T) {
			file := documentHost(t, c.local)
			if c.local == "" {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string]string{"other": ""}
			if c.project != "" {
				files["charly.yml"] = "repo: acme/shop\n" + c.project
			}
			t.Chdir(writeTree(t, files))
			_, n, err := writtenNodeOfCall(typedHere(t), repoSource{}, "near")
			if (err == nil) != (c.want == "") || err != nil && !strings.HasPrefix(err.Error(), c.want) || err == nil && n.Identity != "near" {
				t.Errorf("%+v, %v; want %s", n, err, c.want)
			}
		})
	}
}

// TestAMigrationThatCannotBeWritten: it ends with the reason, and nothing is written.
func TestAMigrationThatCannotBeWritten(t *testing.T) {
	const door, names = "door: {shelf: {width: 1}}\n", "sign: {shelf: {label_of: door}}\n"
	absorb := func(names ...spec.Ref) func(spec.MigrateInput) (spec.MigrateOutput, error) {
		return func(in spec.MigrateInput) (spec.MigrateOutput, error) {
			return spec.MigrateOutput{Body: in.Body, Absorb: names}, nil
		}
	}
	for _, c := range []struct {
		name, doc string
		answer    func(spec.MigrateInput) (spec.MigrateOutput, error)
		want      string
	}{
		{"what the kind says", door, func(spec.MigrateInput) (spec.MigrateOutput, error) {
			return spec.MigrateOutput{}, errors.New("no width")
		}, "no width"},
		{"a node that does not name it", door + "far: {shelf: {}}\n", absorb("far"), `takes over "far", which does not reference it`},
		{"one in which a node stands", door + "sign: {shelf: {label_of: door, in: {shelf: {}}}}\n", absorb("sign"), `takes over "sign", in which other nodes stand`},
		{"one that another names", door + names + "third: {shelf: {beside_of: sign}}\n", absorb("sign"), `takes over "sign", which "third" names too`},
		{"a field with the name of a node in it", "door: {shelf: {width: 1, size: {shelf: {}}}}\n", wide, `its new body has "size", which is the name of a node in it`},
		{"a merge below", "door: {shelf: {width: 1, size: {<<: {width: 2}}}}\n", wide, "charly.yml:3: `<<` takes in"},
		{"a merge", "far: &f {shelf: {width: 1}}\ndoor:\n  shelf:\n    <<: {width: 1}\n", wide, "charly.yml:6: `<<` takes in what stands elsewhere"},
		{"a merge in one that names it", door + "sign: {shelf: {label_of: door, <<: {width: 1}}}\n", wide, "charly.yml:4: `<<` takes in"},
		{"a body under an anchor elsewhere", "far: {shelf: &f {width: 1}}\ndoor: {shelf: *f}\n", wide, `the body of "door" stands elsewhere`},
		{"a node under an anchor elsewhere", "far: &f {shelf: {width: 1}}\ndoor: *f\n", wide, `the body of "door" stands elsewhere`},
		{"a body that another node has too", "door: {shelf: &f {width: 1, hold: [a]}}\nfar: {shelf: *f}\n", wide, "an alias elsewhere takes in what this would change"},
		{"a node that another one is a copy of", "door: &f {shelf: {width: 1}}\nfar: *f\n", wide, "an alias elsewhere takes in what this would change"},
	} {
		t.Run(c.name, func(t *testing.T) {
			written, _, err := migrationOf(t, map[string]string{"charly.yml": shelfHead + c.doc}, "door", c.answer)
			if err == nil || !strings.Contains(err.Error(), c.want) || len(written) > 0 {
				t.Errorf("%v, written %v, want %q", err, written, c.want)
			}
		})
	}
}

// migratingShelf is the plugin of the kind shelf.
type migratingShelf struct {
	pb.CharlyClient
	during func()
}

func (m migratingShelf) Migrate(_ context.Context, in *pb.MigrateInput, _ ...grpc.CallOption) (*pb.MigrateOutput, error) {
	m.during()
	var asked spec.MigrateInput
	if err := json.Unmarshal(in.Migrate, &asked); err != nil {
		return nil, err
	}
	out, err := wide(asked)
	if err != nil {
		return nil, err
	}
	out.Absorb = []spec.Ref{}
	data, err := json.Marshal(out)
	return &pb.MigrateOutput{Migrate: data}, err
}

// TestAPluginAsksForAMigration (D-ROLE-9, D-ROLE-10, D-SCH-13): of a node of the project or of the local document, whether
// or not these load. Core writes the document in the place of the one it read.
func TestAPluginAsksForAMigration(t *testing.T) {
	const wrong = "wrong: {shelf: {width: wide}}\n" // so nothing of this loads
	plugin := shelfPlugin(shelfOld)
	plugin["charly.yml"] += "repo: opencharly/plugin-shelf\n" + wrong + "door:\n    shelf:\n        width: 1\n"
	host, _ := askingIn(t, plugin)
	ctx := sdk.ContextWithCallHeader(t.Context(), fmt.Appendf(nil, `{"call_id":%q,"key":"subcommand:asker","project":"sha256:%064d","deadline":"60s","grace":"10s"}`, askerCall, 0))
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	t.Setenv("CHARLY_CONFIG_HOME", config)
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	project, local := filepath.Join(dir, "charly.yml"), filepath.Join(config, "charly.yml")
	mustWrite(t, local, "near: {description: d}\ndoor: {description: another}\nbad: 7\n")
	read := func(file string) string {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := read(project)
	during := func() {}
	running(t, dir+"#plugin-shelf", migratingShelf{during: func() { during() }}, "kind:shelf", opMigrate)
	ask := func(key, identity string) (spec.MigrateOutput, error) {
		out, err := host.Migrate(ctx, key, spec.NodeRequest{Identity: spec.Ref(identity)})
		return out, err
	}

	for _, c := range []struct {
		key, identity string
		code          codes.Code
		want          string
	}{
		{"kind:candy", "door", codes.InvalidArgument, `"door" is of the kind shelf, not kind:candy`},
		{"kind:shelf", "gone", codes.FailedPrecondition, `no document that could be read has "gone"`},
	} {
		if out, err := ask(c.key, c.identity); status.Code(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s of %s: %+v, %v; want %s", c.key, c.identity, out, err, c.want)
		}
	}
	during = func() { mustWrite(t, project, before+"more: {description: d}\n") }
	if out, err := ask("kind:shelf", "door"); status.Code(err) != codes.Aborted || read(project) != before+"more: {description: d}\n" {
		t.Errorf("the document changed during the call: %+v, %v, and stands as\n%s", out, err, read(project))
	}
	during = func() {}
	if err := os.Chmod(project, 0o640); err != nil {
		t.Fatal(err)
	}
	out, err := ask("kind:shelf", "door")
	if err != nil || jsonOf(t, out) != `{"body":{"size":{"width":1}},"change":["width is size.width"],"absorb":[]}` {
		t.Fatalf("%s, %v", jsonOf(t, out), err)
	}
	if want := strings.Replace(before, "width: 1\n", "size:\n          width: 1\n", 1) + "more: {description: d}\n"; read(project) != want {
		t.Errorf("the project's document:\n%s\nwant\n%s", read(project), want)
	}
	if info, err := os.Stat(project); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("its mode: %v, %v", info.Mode(), err)
	}
	// A kind that never had another form serves no `migrate`, and its node stays as it is.
	running(t, dir+"#plugin-shelf", migratingShelf{}, "kind:shelf", opResolve)
	after := read(project)
	if out, err := ask("kind:shelf", "door"); err != nil || jsonOf(t, out) != `{"body":{"size":{"width":1}},"change":[],"absorb":[]}` || read(project) != after {
		t.Errorf("a kind without a migration: %s, %v, and the document is\n%s", jsonOf(t, out), err, read(project))
	}
	recordCoreCall("direct", hostCoreCall{Key: "subcommand:asker", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall("direct") })
	for request, want := range map[string]string{"verb:shelf {\"identity\":\"door\"}": "is of the kind shelf, not verb:shelf", "kind:shelf {}": "identity: field is required"} {
		key, payload, _ := strings.Cut(request, " ")
		if _, err := hostMigrateRow(withHostCaller(t.Context(), "plugin-asker"), key, []byte(payload), []byte(`{"call_id":"direct"}`)); status.Code(callerror.Answer(err)) != codes.InvalidArgument || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", request, err, want)
		}
	}
	for name, key := range map[string]any{"resolving": resolvingKey{}, "validating": validatingKey{}} {
		recordCoreCall(name, hostCoreCall{Key: "subcommand:asker", Context: context.WithValue(inTheProject(t), key, []*loadedProject{{}})})
		t.Cleanup(func() { forgetCoreCall(name) })
		if _, err := hostMigrateRow(withHostCaller(t.Context(), "plugin-asker"), "kind:shelf", []byte(`{"identity":"door"}`), fmt.Appendf(nil, `{"call_id":%q}`, name)); status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), "a node is being resolved or validated") {
			t.Errorf("while %s: %v", name, err)
		}
	}
	in, end := hostCoreCall{Context: inTheProject(t)}.within(t.Context())
	defer end()
	for identity, want := range map[spec.Ref][2]string{"near": {local, "local_document"}, "door": {project, "document"}} {
		p, n, err := writtenNodeOfCall(in, repoSource{}, identity)
		if err != nil {
			t.Fatal(err)
		}
		if got := [2]string{p.file(n.File), p.lock()}; got != want {
			t.Errorf("%s stands in %v, want %v", identity, got, want)
		}
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
