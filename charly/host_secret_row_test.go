package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// secretDriver is a secret driver that holds one secret.
type secretDriver struct {
	pb.CharlyClient
	asked string
}

func (d *secretDriver) Read(_ context.Context, in *pb.ReadInput, _ ...grpc.CallOption) (*pb.ReadOutput, error) {
	d.asked = string(in.GetRead())
	return &pb.ReadOutput{Read: []byte(`{"value":"aGVsZA=="}`)}, nil
}

// TestAPluginReadsTheSecretsItsCandyLists (D-CAP-10, D-SEC-1): from the host file its `use:` entry names, or
// else from the selected secret driver, and no other secret.
func TestAPluginReadsTheSecretsItsCandyLists(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CHARLY_CONFIG_HOME", config)
	t.Setenv("HOME", "")
	if err := os.WriteFile(filepath.Join(config, "token"), []byte("in a file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := `ask:
  module: github.com/acme/plugin-ask
  provide: {subcommand: {ask: {}}}
  need: {secret: {held: {}}}
  use: {secret: {filed: {src: $CHARLY_CONFIG_HOME/token}, lacking: {src: /nowhere/token}, folder: {src: /}, homeless: {src: ~/token}}}
`
	src := wordSource(t, map[string]map[string]string{"github.com/acme/plugin-ask:v1": {"charly.yml": doc}})
	dir := writeTree(t, map[string]string{"charly.yml": "plugin: {ask: '@github.com/acme/plugin-ask:v1'}\n"})
	r, err := openProject(dir, "", nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	ask, err := r.serving("subcommand:ask.ask")
	if err != nil {
		t.Fatal(err)
	}
	knowCaller(t, ask)

	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	keyring := builtinPlugin{Repo: "github.com/opencharly/plugin-secret-service", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		"charly.yml": {Data: []byte("keyring:\n  module: m\n  provide: {driver: {secret_service: {}}}\n")},
	}}
	builtinPlugins = append(schemaBuiltins(), keyring)
	driver := &secretDriver{}
	running(t, pluginKey(keyring.Repo, "b0"), driver, "driver:secret_service", "read")

	recordCoreCall("c-secret", hostCoreCall{Key: "subcommand:ask", Identity: "", Context: inTheProject(t)})
	t.Cleanup(func() {
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-secret")
		hostAuthMu.Unlock()
	})
	ctx, header := withHostCaller(t.Context(), ask.Key), []byte(`{"call_id":"c-secret"}`)
	for name, want := range map[spec.Name]struct {
		value string
		code  codes.Code
	}{
		"filed":    {"in a file\n", codes.OK},
		"held":     {"held", codes.OK},
		"lacking":  {"", codes.FailedPrecondition},
		"folder":   {"", codes.Unavailable},
		"homeless": {"", codes.Unavailable},
		"other":    {"", codes.PermissionDenied},
	} {
		value, err := hostSecretRow(ctx, name, header)
		got, _ := base64.StdEncoding.DecodeString(string(value))
		if string(got) != want.value || status.Code(err) != want.code {
			t.Errorf("%s = %q, %v; want %q, %s", name, got, err, want.value, want.code)
		}
	}
	for name, want := range map[spec.Name]string{
		"lacking": `unmet: secret "lacking": this host has no /nowhere/token`,
		"folder":  `unavailable: secret "folder": read /: is a directory`,
	} {
		_, err := hostSecretRow(ctx, name, header)
		if got := callerror.Received(err, nil); got == nil || got.Error() != want {
			t.Errorf("the caller reads %q, want %q", got, want)
		}
	}
	if driver.asked != `{"name":"held"}` {
		t.Errorf("the driver was asked %s", driver.asked)
	}
	over, endOver := context.WithCancel(inTheProject(t))
	endOver()
	recordCoreCall("c-over", hostCoreCall{Key: "subcommand:ask", Context: over})
	t.Cleanup(func() { forgetCoreCall("c-over") })
	if value, err := hostSecretRow(ctx, "held", []byte(`{"call_id":"c-over"}`)); err == nil {
		t.Errorf("the driver answers %q for a call that is over", value)
	}
	recordCoreCall("c-other", hostCoreCall{Key: "kind:pod", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall("c-other") })
	for _, call := range []string{"made-up", "c-other"} {
		if _, err := hostSecretRow(ctx, "filed", []byte(`{"call_id":"`+call+`"}`)); status.Code(err) != codes.PermissionDenied {
			t.Errorf("for the call %s, which it does not serve: %v", call, err)
		}
	}
}

// TestADriverWithoutAPluginNamesTheLocalDocument (D-DRV-1, D-PLUG-5): a project's `plugin:` does not choose it.
func TestADriverWithoutAPluginNamesTheLocalDocument(t *testing.T) {
	config := writeTree(t, map[string]string{spec.UnifiedFileName: "driver: {secret: gpg, pod: docker}\n"})
	t.Setenv("CHARLY_CONFIG_HOME", config)
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	builtinPlugins = schemaBuiltins()
	for subsystem, word := range map[string]string{"secret": "gpg", "pod": "docker"} {
		_, err := driverOf(t.Context(), subsystem)
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("driverOf = %v", err)
		}
		said := fmt.Sprintf("%s: the %s driver %s is served by no built-in plugin", filepath.Join(config, spec.UnifiedFileName), subsystem, word)
		for _, part := range []string{said, "`plugin:`"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%q does not say %q", err, part)
			}
		}
	}
}

// TestTheHostSelectsADriver (D-DRV-1): the local document's word, one of its subsystem's drivers, or the default.
func TestTheHostSelectsADriver(t *testing.T) {
	for document, want := range map[string]string{
		"":                           "secret_service",
		"driver: {pod: docker}\n":    "secret_service",
		"driver: {secret: gpg}\n":    "gpg",
		"driver: {secret: podman}\n": "",
		"driver: {secrets: gpg}\n":   "",
	} {
		local := filepath.Join(writeTree(t, map[string]string{"charly.yml": document}), "charly.yml")
		r, err := openProject("", local, schemaBuiltins(), repoSource{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := r.selectedDriver("secret"); got != want || (err == nil) != (want != "") {
			t.Errorf("%q selects %q, %v; want %q", document, got, err, want)
		}
	}
}
