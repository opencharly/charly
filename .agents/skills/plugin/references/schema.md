# A plugin's CUE module

A document writes a word with a value, and the plugin of the word says what that value may be. It does so in
CUE, in a module of its own, which core reads without starting the plugin (D-LOAD-2). Which fields to write,
and in which pattern, is DESIGN's heading *The schema patterns*.

## Where it stands

```text
cue.mod/module.cue      the module, named as in go.mod
schema/*.cue            package schema
params/cue_types_gen.go the Go types, generated
```

A repository holds one CUE module. It imports the shapes of the contract and copies none (D-SCH-2):

```cue
package schema

import "github.com/opencharly/spec/schema"

// #GreetingCheck — a file of the deployment greets somebody.
#GreetingCheck: {
	path!: schema.#GuestPath // the file that is read
	name?: schema.#Text      // whom it greets; anybody when it is absent
}
```

`!` marks a field the author must write and `?` one they may. A default stands in the schema too:
`present: *true | bool`.

The comment of a definition is its documentation, on the site and in the command's help (D-SCH-4).

## The name core looks for

`#`, then the word with each part between `_` or `-` capitalized and joined, then the suffix of its role
(D-SCH-10). The namespace of a word is no part of it.

| The word is | Suffix | Example |
|---|---|---|
| a verb | `Check` | `kernel_param` → `#KernelParamCheck` |
| a capability type | `Type` | `port` → `#PortType` |
| a command's arguments | `Subcommand` | `box` → `#BoxSubcommand` |
| an api's message table | `Api` | `image_load` → `#ImageLoadApi` |
| a deployment kind | `Kind` | `pod` → `#PodKind` |
| a driver that charly's organization does not own | `Driver` | `openshell` → `#OpenshellDriver` |
| a driver it owns | none: its row stands in `spec` | `podman` |
| any other kind | none | `pipeline` → `#Pipeline` |

## Change a field

1. Edit the definition in `schema/`, with the comment that documents the field.
2. Generate the Go type: `go test -run TestTheGoTypeIsGeneratedFromTheSchema . -update`, the test below.
3. Use the field in the plugin. `provide:` and `describe` stay as they are, because the word is the same.
4. Test the schema with a value it must take and one it must refuse, and test what the plugin does with it.
5. When documents that were right become wrong, because a field is renamed, removed or newly required or its default means
   something else, rewrite them in the plugin's `migrate` (D-SCH-5, `/charly-build:migrate`). A new optional field needs none.

**Done when:** `go vet ./...`, `go test ./...` and the checks of the plugin's candy pass. Step 7 of `SKILL.md`
releases it.

## The Go types

**When:** you changed `schema/`. **Do:** generate `params/cue_types_gen.go`; never edit it, and never write a
second Go type for the same value. A test at the root
of the repository, `schema_test.go`, holds the two together:

```go
var update = flag.Bool("update", false, "write params/cue_types_gen.go from the schema")

func TestTheGoTypeIsGeneratedFromTheSchema(t *testing.T) {
	const file = "params/cue_types_gen.go"
	generated, err := schemaparams.Generate("schema", "params")
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(file, generated, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	committed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(generated, committed) {
		t.Errorf("%s is not what the schema generates; run: go test -run %s . -update", file, t.Name())
	}
}
```

`schemaparams` is `github.com/opencharly/spec/schemaparams`. The first time, create `params/` and name the test
file alone, because the plugin does not compile yet: `go test schema_test.go -update`. **Done when:** the test
passes without `-update`. Besides that, the file is `package <the plugin's>` and imports `bytes`, `flag`, `os`
and `testing`. A command needs no Go type of its own, because the SDK hands it `Args`.

**A test of the schema** gives it values it must take and values it must refuse. One that only compiles the
schema passes for a definition that takes everything.

A shape two repositories use is a definition of `spec` instead (D-SCH-11), and lands there first
(`/charly-internals:go`, `references/sdd.md`).
