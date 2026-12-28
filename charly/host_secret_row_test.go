package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	asked []string
}

func (d *secretDriver) Read(_ context.Context, in *pb.ReadInput, _ ...grpc.CallOption) (*pb.ReadOutput, error) {
	d.asked = append(d.asked, string(in.GetRead()))
	return &pb.ReadOutput{Read: []byte(`{"value":"aGVsZA=="}`)}, nil
}

// TestAPluginReadsTheSecretsItsCandyLists (D-CAP-10, D-SEC-1): from the host file its `use:` entry names, or
// else from the selected secret driver, which has the last word on every other name.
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
		"other":    {"held", codes.OK},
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
	slices.Sort(driver.asked)
	if want := []string{`{"name":"held"}`, `{"name":"other"}`}; !slices.Equal(driver.asked, want) {
		t.Errorf("the driver was asked %s, want %s", driver.asked, want)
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
		if _, err := hostSecretRow(ctx, "filed", []byte(`{"call_id":"`+call+`"}`)); status.Code(err) != codes.InvalidArgument {
			t.Errorf("for the call %s, which it does not serve: %v", call, err)
		}
	}
}

// TestTheEntryOfTheDeploymentComesFirst (D-SEC-1): the host file that the deployment names for a secret counts before the
// one the plugin's candy names, and only in a call that is for that deployment.
func TestTheEntryOfTheDeploymentComesFirst(t *testing.T) {
	config := t.TempDir()
	documentHost(t, "")
	t.Setenv("CHARLY_CONFIG_HOME", config)
	for _, name := range []string{"candy", "app", "box", "tool"} {
		if err := os.WriteFile(filepath.Join(config, name), []byte("of the "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const ofCandy = spec.HostPath("$CHARLY_CONFIG_HOME/candy")
	uses := func(file string) string { return "use: {secret: {token: {src: $CHARLY_CONFIG_HOME/" + file + "}}}" }
	p, _ := loadOf(t, "web: {description: d, "+uses("app")+"}\n"+
		"tool: {description: d, "+uses("tool")+"}\n"+
		"box: {description: d, from: lib.base, require: [tool], "+uses("box")+"}\n"+
		"plain: {description: d, from: lib.base, require: [tool]}\n"+
		"app: {pod: {description: d, from: box, "+uses("app")+"}}\n"+
		"again: {pod: {description: d, from: app}}\n"+
		"boxed: {pod: {description: d, from: box}}\n"+
		"tooled: {pod: {description: d, from: plain}}\n"+
		"bare: {pod: {description: d, from: lib.base}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	asks := servingPlugin{Key: "asks@v1", Provide: []spec.Key{"kind:pod"}, Secrets: map[spec.Name]spec.HostPath{"token": ofCandy}}
	for about, want := range map[string]string{
		"app": "of the app", "again": "of the app", "boxed": "of the box", "tooled": "of the tool", "bare": "of the candy", "web": "of the candy", "": "of the candy",
		"gone": "of the candy", // it was taken out of its document while the call ran
	} {
		ctx, header := asking(t, asks, "kind:pod", about)
		value, err := hostSecretRow(ctx, "token", header)
		if got, _ := base64.StdEncoding.DecodeString(string(value)); err != nil || string(got) != want {
			t.Errorf("for %q: %q, %v; want %q", about, got, err, want)
		}
	}
	if err := os.WriteFile(filepath.Join(config, spec.UnifiedFileName), []byte("mine: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, header := asking(t, asks, "kind:pod", "mine")
	if value, err := hostSecretRow(ctx, "token", header); err == nil || !strings.Contains(err.Error(), "the local document does not load") {
		t.Errorf("for a deployment that may name another file: %q, %v", value, err)
	}
}

// readingKind asks core for the secret `token` when it validates a node, and keeps the answers.
type readingKind struct {
	pickyKind
	caller string
	got    []string
}

func (k *readingKind) Validate(ctx context.Context, in *pb.ValidateInput, o ...grpc.CallOption) (*pb.ValidateOutput, error) {
	value, err := hostSecretRow(withHostCaller(context.Background(), k.caller), "token", in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	text, err := base64.StdEncoding.DecodeString(string(value))
	k.got = append(k.got, string(text))
	if err != nil {
		return nil, err
	}
	return k.pickyKind.Validate(ctx, in, o...)
}

// TestAValidateReadsTheSecretOfItsNode (D-ROLE-7, D-CAP-10): a node has its `use:` before it has a resolved value, its
// own one and that of its box.
func TestAValidateReadsTheSecretOfItsNode(t *testing.T) {
	secret := builtinPlugins[slices.IndexFunc(builtinPlugins, func(p builtinPlugin) bool { return p.Repo == "github.com/opencharly/plugin-secret" })]
	file := documentHost(t, "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base, use: {secret: {token: {src: $CHARLY_CONFIG_HOME/box}}}}\n"+
		"mine: {pod: {description: d, from: store, use: {secret: {token: {src: $CHARLY_CONFIG_HOME/own}}}}}\nplain: {pod: {description: d, from: store}}\n")
	builtinPlugins = append(builtinPlugins, secret)
	for _, name := range []string{"own", "box"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(file), name), []byte("of its "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	pod := hostPlugin(t, "kind:pod")
	knowCaller(t, servingPlugin{Key: pod.Key, Provide: []spec.Key{"kind:pod"}, Secrets: map[spec.Name]spec.HostPath{"token": ""}})
	kind := &readingKind{caller: pod.Key}
	running(t, pod.Key, kind, "kind:pod", "validate")
	outside := &callProject{work: newCommandWork(false)}
	outside.outcome.Store(&loadOutcome{err: noProjectError{"/"}})
	if _, err := standingDocument(withProject(t.Context(), outside), file); err != nil {
		t.Fatal(err)
	}
	if slices.Sort(kind.got); !slices.Equal(kind.got, []string{"of its box", "of its own"}) {
		t.Errorf("while they are validated, the nodes got %q", kind.got)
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
