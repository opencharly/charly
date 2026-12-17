package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
)

// writeExternalProbeRepo stages a test-owned out-of-process plugin repository: a candy at
// candy/plugin-example-deploy declaring kind:exampledeploy, whose cmd/serve main serves the
// released Charly method table over the D-PROTO-2 Unix-socket gRPC transport. The module copies the host Go graph so the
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
      - kind:exampledeploy
    source: github.com/opencharly/plugin-example-deploy/candy/plugin-example-deploy
`)
	write(filepath.Join("schema", "exampledeploy.cue"), `#ExampledeployInput: { marker?: string }
`)
	write("main.go", `package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

//go:embed schema/*.cue
var schemaFS embed.FS

func NewMeta() *sdk.Meta {
	return sdk.NewMeta([]sdk.ProvidedCapability{{Class: "kind", Word: "exampledeploy", InputDef: "#ExampledeployInput"}}, schemaFS)
}

type server struct{ *sdk.Meta }

func NewServer() pb.CharlyServer { return server{NewMeta()} }

func (server) Resolve(_ context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	var node spec.NodeInput
	if len(in.GetResolve()) > 0 {
		if err := json.Unmarshal(in.GetResolve(), &node); err != nil {
			return nil, err
		}
	}
	body := map[string]any(node.Body)
	if body == nil {
		body = map[string]any{}
	}
	body["host_env"] = os.Getenv("CHARLY_TEST_HOST_LEAK")
	body["host_socket_set"] = os.Getenv("CHARLY_HOST_SOCKET") != ""
	pluginSock := os.Getenv("CHARLY_PLUGIN_SOCKET")
	hostSock := os.Getenv("CHARLY_HOST_SOCKET")
	body["plugin_socket_set"] = pluginSock != ""
	body["env_count"] = len(os.Environ())
	if fi, err := os.Stat(pluginSock); err == nil {
		body["plugin_socket_mode"] = fmt.Sprintf("%04o", fi.Mode().Perm())
	}
	if fi, err := os.Stat(hostSock); err == nil {
		body["host_socket_mode"] = fmt.Sprintf("%04o", fi.Mode().Perm())
	}
	value := spec.Opaque(body)
	b, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	d, err := storekit.DigestOf(b)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(spec.ResolveOutput{Value: value, Digest: spec.Digest(d)})
	if err != nil {
		return nil, err
	}
	return &pb.ResolveOutput{Resolve: out}, nil
}

func CLIMain(_ []string) int { return 1 }

func main() { transport.Main(NewServer(), CLIMain) }
`)
	return root
}

// TestExternalProbeServesResolveRow drives the test-owned plugin over the D-PROTO-2 socket transport through the
// same on-demand connect path the host uses and asserts the released resolve row round-trips a
// node body back as its resolved value.
func TestExternalProbeServesResolveRow(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	isolatePluginSearch(t, t.TempDir())
	t.Setenv("CHARLY_PLUGIN_ONLY", "1")
	repo := writeExternalProbeRepo(t)
	t.Setenv(proc.RepoOverrideEnv, "opencharly/plugin-example-deploy="+repo)
	t.Chdir(t.TempDir())

	t.Setenv("CHARLY_TEST_HOST_LEAK", "host-environment-must-not-reach-a-plugin")
	prov, ok := connectPluginByWordRef(ClassKind, "exampledeploy", "", "@github.com/opencharly/plugin-example-deploy/candy/plugin-example-deploy")
	if !ok {
		t.Fatal("the external probe did not connect")
	}
	res, err := prov.Invoke(context.Background(), &Operation{
		Reserved: "exampledeploy",
		Op:       opResolve,
		Params:   json.RawMessage(`{"marker":"ok"}`),
	})
	if err != nil {
		t.Fatalf("resolve row over the plugin socket: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(res.JSON, &got); err != nil {
		t.Fatalf("decode resolve reply: %v (raw %s)", err, res.JSON)
	}
	if got["marker"] != "ok" {
		t.Fatalf("resolve value = %v, want marker ok", got)
	}
	if got["host_env"] != "" {
		t.Fatalf("the plugin inherited the host environment: CHARLY_TEST_HOST_LEAK=%v (D-PROTO-2)", got["host_env"])
	}
	if got["host_socket_set"] != true {
		t.Fatalf("the plugin did not receive CHARLY_HOST_SOCKET: %v", got)
	}
	if got["plugin_socket_set"] != true {
		t.Fatalf("the plugin did not receive CHARLY_PLUGIN_SOCKET: %v", got)
	}
	if got["env_count"] != float64(2) {
		t.Fatalf("the plugin environment has %v variables, want exactly the two D-PROTO-2 socket variables", got["env_count"])
	}
	if got["plugin_socket_mode"] != "0600" || got["host_socket_mode"] != "0600" {
		t.Fatalf("socket modes plugin=%v host=%v, want both 0600 (D-PROTO-2)", got["plugin_socket_mode"], got["host_socket_mode"])
	}
}
