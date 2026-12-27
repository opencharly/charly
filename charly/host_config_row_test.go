package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TestAPluginReadsItsOwnSection (D-STORE-2, D-SCH-10): `get` of `config` answers the caller's section of the local
// document, judged and filled by the definition its module gives it, and never the section of another plugin.
func TestAPluginReadsItsOwnSection(t *testing.T) {
	module := func(schema string) fstest.MapFS {
		return fstest.MapFS{
			"cue.mod/module.cue": {Data: []byte("module: \"example.com/keep\"\nlanguage: version: \"v0.18.0\"\n")},
			"schema/keep.cue":    {Data: []byte("package schema\n\n" + schema + "\n")},
		}
	}
	const section = `#KeepAllSection: {image: *3 | int, daemon?: {...}}`
	for name, c := range map[string]struct {
		document, schema, want string
		code                   codes.Code
	}{
		"its own":            {"section: {keep-all: {image: 5, daemon: {log: true}}, other: {token: x}}\n", section, `{"config":{"daemon":{"log":true},"image":5}}`, codes.OK},
		"a default":          {"section: {keep-all: {}}\n", section, `{"config":{"image":3}}`, codes.OK},
		"none written":       {"section: {other: {token: x}}\n", section, `{"config":{"image":3}}`, codes.OK},
		"no document":        {"", section, `{"config":{"image":3}}`, codes.OK},
		"another field":      {"section: {keep-all: {imago: 5}}\n", section, "", codes.InvalidArgument},
		"another type":       {"section: {keep-all: {image: many}}\n", section, "", codes.InvalidArgument},
		"no name":            {"section: {keep_all: {image: 5}}\n", section, "", codes.InvalidArgument},
		"no mapping":         {"section: 7\n", section, "", codes.InvalidArgument},
		"it takes none":      {"section: {other: {token: x}}\n", `#KeepAllType: {}`, `{"config":{}}`, codes.OK},
		"given all the same": {"section: {keep-all: {image: 5}}\n", `#KeepAllType: {}`, "", codes.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			config := t.TempDir()
			t.Setenv("CHARLY_CONFIG_HOME", config)
			if err := os.WriteFile(filepath.Join(config, spec.UnifiedFileName), []byte(c.document), 0o600); err != nil {
				t.Fatal(err)
			}
			before := builtinPlugins
			t.Cleanup(func() { builtinPlugins = before })
			builtinPlugins = schemaBuiltins()
			key := pluginKey("github.com/acme/plugin-keep-all", "v1")
			knowCaller(t, servingPlugin{Key: key, Repo: "github.com/acme/plugin-keep-all", Tree: module(c.schema), Provide: []spec.Key{"kind:keep"}})
			const id = "22222222222222222222222222222222"
			recordCoreCall(id, hostCoreCall{Key: "kind:keep", Context: inTheProject(t)})
			t.Cleanup(func() { forgetCoreCall(id) })
			header, err := json.Marshal(map[string]string{"call_id": id, "key": "kind:keep", "project": aProject, "deadline": "60s", "grace": "10s"})
			if err != nil {
				t.Fatal(err)
			}
			out, err := overSocket(t, coreHostServerFor(key)).Get(t.Context(), &pb.GetInput{Get: []byte(`{"config":{}}`), HeaderJson: header})
			err = callerror.Received(err, out.GetErrorJson())
			if status.Code(err) != c.code || string(out.GetGet()) != c.want {
				t.Errorf("get config = %s, %v; want %s, %s", out.GetGet(), err, c.want, c.code)
			}
		})
	}
}
