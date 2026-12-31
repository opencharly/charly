# A complete command plugin

The repository `example.org/me/plugin-hello` serves the command `hello`. Its candy is step 3 of `SKILL.md`.
The plugin is one package, which charly can carry in its binary. A program of a few lines serves the same
package when charly starts it as a process.

```text
charly.yml            the candy: module, provide
go.mod                module example.org/me/plugin-hello
cue.mod/module.cue    the CUE module
schema/hello.cue      what the command takes
plugin.go             the plugin
cmd/serve/main.go     the program: the path charly builds
```

The Go tools write `go.mod` and `go.sum`, once the Go files stand:

```sh
go mod init example.org/me/plugin-hello
go get github.com/opencharly/sdk@latest github.com/opencharly/spec@latest
go mod tidy
```

Then write `cue.mod/module.cue`. Its `language: version:` is the CUE language version the toolchain pins (`toolchain.cue`), and its `deps` names the `spec` release that `go.mod` has:

```cue
module: "example.org/me/plugin-hello"
language: version: "v0.18.1"
deps: "github.com/opencharly/spec@v0": v: "<the release in go.mod>"
```

`schema/hello.cue`. A call gives a command `args`, the words the person typed after it:

```cue
package schema

import "github.com/opencharly/spec/schema"

// #HelloSubcommand — whom to greet.
#HelloSubcommand: {args?: [...schema.#Text]}
```

`plugin.go`:

```go
// Package hello is the plugin of the command `hello`.
package hello

import (
	"context"
	"errors"
	"fmt"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

type server struct{ *sdk.Meta }

// NewServer is the plugin, wherever it runs.
func NewServer() pb.CharlyServer {
	d := spec.DescribeOutput{Module: "example.org/me/plugin-hello"}
	d.Method.Subcommand = map[string][]spec.Word{"hello": {"run"}}
	return server{sdk.NewMeta(d)}
}

// CLIMain answers a person who starts the program by hand.
func CLIMain([]string) int { fmt.Println("charly starts this program"); return 2 }

func (server) Run(stream pb.Charly_RunServer) error {
	return sdk.ServeCommand(stream, "hello", func(_ context.Context, c sdk.Command) error {
		if len(c.Args) == 0 {
			return errors.New("name whom to greet")
		}
		_, err := fmt.Fprintln(c.Stdout, "hello", c.Args[0])
		return err
	})
}
```

`cmd/serve/main.go`:

```go
package main

import (
	hello "example.org/me/plugin-hello"
	"github.com/opencharly/sdk"
)

func main() { sdk.Main(hello.NewServer(), hello.CLIMain) }
```

## What each part is for

- **`sdk.Meta` answers `describe`** with the module and the methods per key. Those are the keys of `provide:`,
  and the module is the candy's `module:`. A row the server does not implement is refused.
- **`sdk.ServeCommand` answers `run`.** The function gets one call: what the person typed after the word,
  the directory they typed it in, the root of the project, and where the output goes. An error it returns is
  printed, and the command ends with status 1.
- **`sdk.Main` serves on the socket charly gives the process.** It takes `CLIMain` for a start by hand.

`hello.hello Ada` prints `hello Ada` and ends with 0. `hello.hello` prints `name whom to greet` and ends with 1.

## Another role

The candy names the key under its role, `describe` lists that role's methods, and the server implements their
rows. DESIGN's method table says which they are.

A **verb** answers `check`, and `sdk.CheckRow` does that row for it. This one, of `example.org/me/plugin-greeting`,
has `provide: {verb: {greeting: {}}}` and the schema that `references/schema.md` shows:

```go
//go:embed cue.mod schema
var schema embed.FS

type server struct {
	*sdk.Meta
	*sdk.CheckRow
}

// NewServer is the plugin, wherever it runs.
func NewServer() pb.CharlyServer {
	d := spec.DescribeOutput{Module: "example.org/me/plugin-greeting"}
	d.Method.Verb = map[string][]spec.Word{"greeting": {"check"}}
	return server{sdk.NewMeta(d), sdk.NewCheckRow(verb{}, schema, "schema")}
}

type verb struct{}

func (verb) Reserved() string { return "greeting" }

func (verb) RunVerb(ctx context.Context, cc spec.CheckContext, step *spec.Step) spec.CheckOutput {
	var in params.GreetingCheck
	raw, err := json.Marshal(step.Input)
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
	}
	text, stderr, code, err := cc.Exec().RunCapture(ctx, "cat -- "+shellquote.ShellQuote(string(in.Path)))
	if err != nil {
		return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
	}
	if code != 0 || !strings.Contains(text, "hello "+string(in.Name)) {
		return spec.CheckOutput{ExitStatus: 1, Stdout: text, Stderr: stderr}
	}
	return spec.CheckOutput{Stdout: text}
}
```

`params` is generated from the schema. `RunVerb` makes one observation (D-ROLE-5) and answers with its output
and status; the check's own `stdout` and `retry` are core's to apply. `cc.Exec()` runs a command where the
deployment runs, so quote what an author wrote. Its imports are those of the command without `errors`, and
`encoding/json`, `strings`, `github.com/opencharly/spec/shellquote` and `example.org/me/plugin-greeting/params`.

A project uses the verb in a step, by its name under the plugin's namespace:

```yaml
repo: example/shop
plugin:
    greeting: '@example.org/me/plugin-greeting:<tag>'
web:
    description: A page that greets.
    package: [nginx]
    step:
        - check: the page greets Ada
          greeting.greeting: {path: /srv/hello.txt, name: Ada}
```

`charly box validate` accepts it, and refuses a misspelled field such as `nam:` at its line. A check run then
observes a deployment (`/charly-check:check`): once with the file as it should be, and once without it, which has to fail.
