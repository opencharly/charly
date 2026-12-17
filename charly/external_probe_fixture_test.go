package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeExternalProbeRepo stages a test-owned out-of-process plugin repository: a candy at
// candy/plugin-example-deploy declaring deploy:exampledeploy, whose cmd/serve main serves the
// released Charly method table over go-plugin gRPC. The module copies the host Go graph so the
// test child always builds against the pinned sdk/spec wire with no fetched plugin release.
func writeExternalProbeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	srcDir := filepath.Join(root, "candy", "plugin-example-deploy")
	if err := os.MkdirAll(filepath.Join(srcDir, "schema"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "go.mod" {
			_, rest, ok := strings.Cut(string(b), "\n")
			if !ok {
				t.Fatal("go.mod is missing its module directive")
			}
			b = []byte("module github.com/opencharly/plugin-example-deploy/candy/plugin-example-deploy\n" + rest)
		}
		if err := os.WriteFile(filepath.Join(srcDir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write := func(rel, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(srcDir, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("charly.yml", `example-deploy:
  description: Test-owned external deploy probe.
  plugin:
    providers:
      - deploy:exampledeploy
    source: github.com/opencharly/plugin-example-deploy/candy/plugin-example-deploy
`)
	write(filepath.Join("schema", "exampledeploy.cue"), `#ExampledeployInput: { marker?: string }
`)
	write("main.go", `package main

import (
	"embed"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

//go:embed schema/*.cue
var schemaFS embed.FS

func NewMeta() *sdk.Meta {
	return sdk.NewMeta([]sdk.ProvidedCapability{{Class: "deploy", Word: "exampledeploy", InputDef: "#ExampledeployInput"}}, schemaFS)
}

type server struct{ *sdk.Meta }

func NewServer() pb.CharlyServer { return server{NewMeta()} }

func CLIMain(_ []string) int { return 1 }

func main() { transport.Main(NewServer(), CLIMain) }
`)
	return root
}
