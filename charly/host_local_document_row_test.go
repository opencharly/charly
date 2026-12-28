package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// documentCaller is a plugin that asks for the local document in one call core made for it.
type documentCaller struct {
	t      *testing.T
	caller string
	client pb.CharlyClient
	header []byte
}

// calling records a call of method on key, served by a plugin of its own whose candy lists these rows of core, and is
// that plugin's connection to its host service.
func calling(t *testing.T, key, method string, rows ...spec.Word) documentCaller {
	t.Helper()
	id := fmt.Sprintf("%032x", sha256.Sum256(fmt.Append(nil, t.Name(), key, method, rows, time.Now().UnixNano())))[:32]
	knowCaller(t, servingPlugin{Key: id, Provide: []spec.Key{spec.Key(key)}, Rows: rows})
	recordCoreCall(id, hostCoreCall{Key: key, Method: method, Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(id) })
	header, err := json.Marshal(spec.CallHeader{
		CallID: spec.CallId(id), Key: spec.Key(key), Project: spec.Digest(noProjectDigest), Deadline: "60s", Grace: "10s",
	})
	if err != nil {
		t.Fatal(err)
	}
	return documentCaller{t, id, overSocket(t, coreHostServerFor(id)), header}
}

// aWriter is the run of a command whose candy lists the store.
func aWriter(t *testing.T) documentCaller {
	return calling(t, "subcommand:migrate", opRun, "local_document")
}

func (c documentCaller) get() (content string, read spec.Digest, err error) {
	c.t.Helper()
	out, err := c.client.Get(c.t.Context(), &pb.GetInput{Get: []byte(`{"local_document":{}}`), HeaderJson: c.header})
	if err != nil {
		return "", "", err
	}
	var value spec.StoreValueWire
	if err := json.Unmarshal(out.GetGet(), &value); err != nil || value.LocalDocument == nil {
		c.t.Fatalf("get answers %s, %v", out.GetGet(), err)
	}
	data, err := base64.StdEncoding.DecodeString(string(value.LocalDocument.Content))
	return string(data), value.LocalDocument.Read, err
}

func (c documentCaller) put(content string, read spec.Digest) (spec.Digest, error) {
	c.t.Helper()
	put, err := json.Marshal(spec.PutInputWire{Key: struct{}{}, LocalDocument: &spec.LocalDocument{
		Content: spec.Base64(base64.StdEncoding.EncodeToString([]byte(content))), Read: read,
	}})
	if err != nil {
		c.t.Fatal(err)
	}
	out, err := c.client.Put(c.t.Context(), &pb.PutInput{Put: put, HeaderJson: c.header})
	if err != nil {
		return "", err
	}
	var value spec.PutOutput
	return value.Digest, json.Unmarshal(out.GetPut(), &value)
}

// documentHost is a host with the local document content, and the file it is in.
func documentHost(t *testing.T, content string) string {
	t.Helper()
	dir := writeTree(t, map[string]string{"charly.yml": content})
	t.Setenv("CHARLY_CONFIG_HOME", dir)
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	before := builtinPlugins
	builtinPlugins = schemaBuiltins()
	t.Cleanup(func() { builtinPlugins = before })
	return filepath.Join(dir, "charly.yml")
}

// withoutAHome is an environment that names no place for anything of charly.
func withoutAHome(t *testing.T) {
	t.Helper()
	for _, name := range []string{"CHARLY_CONFIG_HOME", "CHARLY_STATE_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "HOME"} {
		t.Setenv(name, "")
	}
}

func holds(t *testing.T, file, want string) {
	t.Helper()
	if got, err := os.ReadFile(file); err != nil || string(got) != want {
		t.Errorf("%s holds %q, %v; want %q", file, got, err, want)
	}
}

// TestOnlyACommandThatListsItReachesTheLocalDocument (D-DOC-4, D-ROLE-7).
func TestOnlyACommandThatListsItReachesTheLocalDocument(t *testing.T) {
	const document = "port_range: {from: 41000, to: 42000}\n"
	file := documentHost(t, document)
	for name, c := range map[string]struct {
		key, method string
		rows        []spec.Word
		want        codes.Code
	}{
		"a command that lists it":    {"subcommand:deploy", opRun, []spec.Word{"local_document"}, codes.OK},
		"one that lists nothing":     {"subcommand:deploy", opRun, nil, codes.PermissionDenied},
		"one that lists another row": {"subcommand:deploy", opRun, []spec.Word{"transition"}, codes.PermissionDenied},
		"a call that is no run":      {"subcommand:deploy", "describe", []spec.Word{"local_document"}, codes.PermissionDenied},
		"a kind that lists it":       {"kind:pod", opResolve, []spec.Word{"local_document"}, codes.PermissionDenied},
	} {
		caller := calling(t, c.key, c.method, c.rows...)
		content, read, err := caller.get()
		if status.Code(err) != c.want || err == nil && content != document {
			t.Errorf("%s: get = %q, %v; want %s", name, content, err, c.want)
		}
		if err != nil {
			read = spec.Digest(contentDigest([]byte(document)))
		}
		if _, err := caller.put(document, read); status.Code(err) != c.want {
			t.Errorf("%s: put: %v; want %s", name, err, c.want)
		}
	}
	holds(t, file, document)

	other := calling(t, "subcommand:other", opRun, "local_document")
	other.header = aWriter(t).header
	if _, _, err := other.get(); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a plugin that names the call of another one: %v", err)
	}
}

// TestTheFirstPutMakesTheDirectoryOfTheLocalDocument: a machine that has no config directory yet can write its
// local document (D-DOC-4).
func TestTheFirstPutMakesTheDirectoryOfTheLocalDocument(t *testing.T) {
	documentHost(t, "")
	dir := filepath.Join(t.TempDir(), "config", "charly")
	t.Setenv("CHARLY_CONFIG_HOME", dir)
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.put("port_range: {from: 41000, to: 42000}\n", read); err != nil {
		t.Fatal(err)
	}
	holds(t, filepath.Join(dir, "charly.yml"), "port_range: {from: 41000, to: 42000}\n")
}

// TestALocalDocumentIsReplacedWhole (D-PROTO-19): a put answers the digest its content has for the next put, one
// made from an older document is a conflict, and one that does not load is refused whatever stands there.
func TestALocalDocumentIsReplacedWhole(t *testing.T) {
	file := documentHost(t, "port_range: {from: 41000, to: 42000}\n")
	c := aWriter(t)
	_, first, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.put("port_range: {from: 43000, to: 44000}\n", first)
	if err != nil {
		t.Fatal(err)
	}
	if _, read, err := c.get(); err != nil || read != second {
		t.Errorf("get reads %s, %v; the put answered %s", read, err, second)
	}
	if _, err := c.put("driver: {}\n", first); status.Code(err) != codes.Aborted {
		t.Errorf("a put made from an older document: %v", err)
	}
	if _, err := c.put("drivers: {}\n", first); status.Code(err) != codes.Aborted {
		t.Errorf("one made from an older document that does not load either: %v, want the conflict", err)
	}
	refused := func(now string, read spec.Digest) {
		t.Helper()
		for what, content := range map[string]string{
			"an unknown driver": "driver: {secret: podman}\n", "an unknown field": "drivers: {}\n", "no YAML": "driver: {\n",
			"an import that is not there": "import: {lib: {path: /nowhere/lib}}\n",
		} {
			if _, err := c.put(content, read); status.Code(err) != codes.InvalidArgument {
				t.Errorf("%s: %v", what, err)
			}
		}
		holds(t, file, now)
	}
	refused("port_range: {from: 43000, to: 44000}\n", second)

	const broken = "drivers: {}\n"
	if err := errors.Join(os.WriteFile(file, []byte(broken), 0o640), os.Chmod(file, 0o640)); err != nil {
		t.Fatal(err)
	}
	content, read, err := c.get()
	if err != nil || content != broken {
		t.Fatalf("a document that does not load reads as %q, %v", content, err)
	}
	refused(broken, read)
	if _, err := c.put("driver: {}\n", read); err != nil {
		t.Errorf("a document that loads, in the place of one that does not: %v", err)
	}
	holds(t, file, "driver: {}\n")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the document has the mode %v, %v; it had 0640", info.Mode(), err)
	}
}

// pickyKind is a kind that refuses a node described as wrong.
type pickyKind struct{ pb.CharlyClient }

func (pickyKind) Validate(_ context.Context, in *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	var asked spec.ValidateInput
	if err := json.Unmarshal(in.GetValidate(), &asked); err != nil {
		return nil, err
	}
	out := spec.ValidateOutput{Diagnostic: []spec.Diagnostic{}}
	if asked.Body["description"] == "wrong" {
		out.Diagnostic = append(out.Diagnostic, spec.Diagnostic{Severity: "error", Message: "the kind refuses it"})
	}
	reply, err := json.Marshal(out)
	return &pb.ValidateOutput{Validate: reply}, err
}

// Resolve says for which node it was asked.
func (pickyKind) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	var asked spec.NodeInput
	if err := json.Unmarshal(in.GetResolve(), &asked); err != nil {
		return nil, err
	}
	return &pb.ResolveOutput{Resolve: fmt.Appendf(nil, `{"value":{"picked":%q},"digest":%q}`, asked.Identity, aDigest)}, nil
}

// hostPlugin is the built-in plugin of this host that serves key.
func hostPlugin(t *testing.T, key spec.Key) servingPlugin {
	t.Helper()
	host, err := openProject("", filepath.Join(t.TempDir(), "charly.yml"), builtinPlugins, repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range host.builtins() {
		if slices.Contains(p.Words, key) {
			return p
		}
	}
	t.Fatalf("no built-in plugin serves %s", key)
	return servingPlugin{}
}

func builtinCandy(t *testing.T) servingPlugin { return hostPlugin(t, "kind:candy") }

// pickyCandies makes pickyKind serve the candies of this host.
func pickyCandies(t *testing.T) {
	t.Helper()
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate", "resolve")
}

// TestALocalDocumentIsJudgedWithItsImports (D-DOC-3): a node may name one of a repository the document imports,
// and its kind judges it.
func TestALocalDocumentIsJudgedWithItsImports(t *testing.T) {
	documentHost(t, "")
	pickyCandies(t)
	lib := writeTree(t, map[string]string{"charly.yml": "repo: acme/lib\ntool: {description: a tool}\n"})
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	document := "import: {lib: {path: " + lib + "}}\nmine: {description: %s, require: [%s]}\n"
	if _, err := c.put(fmt.Sprintf(document, "mine", "lib.tol"), read); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "lib.tol") {
		t.Errorf("a node the import lacks: %v", err)
	}
	if _, err := c.put(fmt.Sprintf(document, "wrong", "lib.tool"), read); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "the kind refuses it") {
		t.Errorf("a node its kind refuses: %v", err)
	}
	if _, err := c.put(fmt.Sprintf(document, "mine", "lib.tool"), read); err != nil {
		t.Errorf("a node of the import: %v", err)
	}
}

// meanwhile is a kind that does something else while it judges a node.
type meanwhile struct {
	pickyKind
	do func()
}

func (k meanwhile) Validate(ctx context.Context, in *pb.ValidateInput, opts ...grpc.CallOption) (*pb.ValidateOutput, error) {
	k.do()
	return k.pickyKind.Validate(ctx, in, opts...)
}

// TestAPutFindsWhatAnotherWroteMeanwhile (D-PROTO-19): the other one writes after the put has compared and before it
// writes, while a kind judges the new document.
func TestAPutFindsWhatAnotherWroteMeanwhile(t *testing.T) {
	const other = "driver: {secret: gpg}\n"
	file := documentHost(t, "driver: {}\n")
	judged := 0
	running(t, builtinCandy(t).Key, meanwhile{do: func() {
		judged++
		if err := os.WriteFile(file, []byte(other), 0o600); err != nil {
			t.Error(err)
		}
	}}, "kind:candy", "validate", "resolve")
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.put("mine: {description: d}\n", read); status.Code(err) != codes.Aborted || judged != 1 {
		t.Errorf("the put after another one: %v, with %d nodes judged; want a conflict after one", err, judged)
	}
	holds(t, file, other)
}

// TestAnInvalidPutAfterAnotherIsAConflict (D-PROTO-19): the one who wrote meanwhile comes first, so the command is told
// to read again and not that its own document is wrong.
func TestAnInvalidPutAfterAnotherIsAConflict(t *testing.T) {
	const other = "driver: {secret: gpg}\n"
	file := documentHost(t, "driver: {}\n")
	running(t, builtinCandy(t).Key, meanwhile{do: func() {
		if err := os.WriteFile(file, []byte(other), 0o600); err != nil {
			t.Error(err)
		}
	}}, "kind:candy", "validate", "resolve")
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.put("mine: {description: wrong}\n", read); status.Code(err) != codes.Aborted {
		t.Errorf("a document its kind refuses, after another one wrote: %v, want a conflict", err)
	}
	holds(t, file, other)
}

// lasting makes ctx the context of the call the plugin serves.
func (c documentCaller) lasting(ctx context.Context) {
	c.t.Helper()
	var header spec.CallHeader
	if err := json.Unmarshal(c.header, &header); err != nil {
		c.t.Fatal(err)
	}
	recordCoreCall(string(header.CallID), hostCoreCall{Key: "subcommand:migrate", Method: opRun, Context: ctx})
}

// TestAPutWritesOnlyUnderTheLock (D-PROTO-8, D-PROTO-19): a put waits for the one that holds the lock only as long as
// its own call lasts, and then writes nothing. The lock is no file beside the document (D-LAW-6).
func TestAPutWritesOnlyUnderTheLock(t *testing.T) {
	file := documentHost(t, "driver: {}\n")
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	release, err := lockHost(t.Context(), "local_document")
	if err != nil {
		t.Fatal(err)
	}
	const next = "port_range: {from: 41000, to: 42000}\n"
	brief, end := context.WithTimeout(inTheProject(t), 100*time.Millisecond)
	defer end()
	c.lasting(brief)
	if _, err := c.put(next, read); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("a put while another one holds the lock: %v, want deadline", err)
	}
	holds(t, file, "driver: {}\n")
	if err := release(); err != nil {
		t.Fatal(err)
	}
	c.lasting(t.Context())
	if _, err := c.put(next, read); err != nil {
		t.Errorf("a put after the lock is free: %v", err)
	}
	if beside, err := os.ReadDir(filepath.Dir(file)); err != nil || len(beside) != 1 {
		t.Errorf("beside the document: %v, %v", beside, err)
	}
}

// TestALocalDocumentThatCannotBeReadOrWritten (D-PROTO-19): no get and no put reports success then.
func TestALocalDocumentThatCannotBeReadOrWritten(t *testing.T) {
	file := documentHost(t, "")
	c := aWriter(t)
	_, empty, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	running(t, builtinCandy(t).Key, meanwhile{do: func() { // a file takes the place of the directory while the new one is judged
		if err := errors.Join(os.RemoveAll(filepath.Dir(file)), os.WriteFile(filepath.Dir(file), nil, 0o600)); err != nil {
			t.Error(err)
		}
	}}, "kind:candy", "validate", "resolve")
	if digest, err := c.put("mine: {description: d}\n", empty); digest != "" || status.Code(err) != codes.Unavailable {
		t.Errorf("a put that cannot write: %q, %v", digest, err)
	}
	if err := errors.Join(os.Remove(filepath.Dir(file)), os.MkdirAll(file, 0o700)); err != nil { // a directory in its place
		t.Fatal(err)
	}
	if _, _, err := c.get(); status.Code(err) != codes.Unavailable {
		t.Errorf("a get of a document that cannot be read: %v", err)
	}
	if _, err := c.put("driver: {}\n", empty); status.Code(err) != codes.Unavailable {
		t.Errorf("a put over a document that cannot be read: %v", err)
	}
	ctx := withHostCaller(t.Context(), c.caller)
	if _, err := hostPutLocalDocument(ctx, spec.LocalDocument{Content: "%", Read: empty}, c.header); err == nil || !strings.Contains(err.Error(), "illegal base64") {
		t.Errorf("a content that is no base64: %v", err)
	}
	if err := errors.Join(os.Remove(file), os.WriteFile(file, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(file, "cache"))
	if _, err := c.put("driver: {}\n", empty); err == nil {
		t.Error("a put is judged on a host whose cache cannot be opened")
	}
	holds(t, file, "")
	withoutAHome(t)
	_, _, got := c.get()
	_, put := c.put("driver: {}\n", empty)
	for _, err := range []error{got, put} {
		if err == nil || !strings.Contains(err.Error(), "resolve config root") {
			t.Errorf("a host without a place for it: %v", err)
		}
	}
}

// TestAStalePutIsNotJudged (D-PROTO-19): judging can fetch what the document names, so a put that has lost already does
// not come to it. A document with a plugin that may not be there is refused.
func TestAStalePutIsNotJudged(t *testing.T) {
	documentHost(t, "")
	judged := 0
	running(t, builtinCandy(t).Key, meanwhile{do: func() { judged++ }}, "kind:candy", "validate", "resolve")
	c := aWriter(t)
	if _, err := c.put("mine: {description: d}\n", spec.Digest(contentDigest([]byte("another one")))); status.Code(err) != codes.Aborted || judged > 0 {
		t.Errorf("%v, judged %d times, want a conflict and no judgement", err, judged)
	}
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	foreign := writeTree(t, map[string]string{
		"cue.mod/module.cue": "module: \"github.com/acme/plugin-p@v0\"\nlanguage: {version: \"v0.18.0\"}\n", "schema/p.cue": "package schema\n#PSubcommand: {}\n",
		"charly.yml": "repo: acme/plugin-p\np:\n  module: example.com/p\n  need: {host: {local_document: {}}}\n  provide: {subcommand: {p: {}}}\n",
	})
	t.Setenv("CHARLY_REPO_OVERRIDE", "acme/plugin-p="+foreign)
	if _, err := c.put("plugin: {p: '@github.com/acme/plugin-p:0123456789012345678901234567890123456789'}\n", read); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "only charly's own plugins may") {
		t.Errorf("a document with a plugin that may not list the row: %v", err)
	}
}

// TestTheWaitForAHostLockHasNoOtherEnd (D-PROTO-8): a call without a deadline waits until the holder is done, and a state
// root that holds no lock is told.
func TestTheWaitForAHostLockHasNoOtherEnd(t *testing.T) {
	documentHost(t, "")
	release, err := lockHost(t.Context(), "local_document")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		again, err := lockHost(t.Context(), "local_document")
		if err == nil {
			err = again()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("it does not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Errorf("after the holder is done: %v", err)
	}
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(writeTree(t, map[string]string{"state": ""}), "state"))
	if release, err := lockHost(t.Context(), "local_document"); release != nil || status.Code(callerror.Answer(err)) != codes.Unavailable {
		t.Errorf("a state root that is a file: %v", err)
	}
	withoutAHome(t)
	if release, err := lockHost(t.Context(), "local_document"); release != nil || err == nil || !strings.Contains(err.Error(), "resolve state root") {
		t.Errorf("a host without a state root: %v", err)
	}
}

// endsUnnoticed is a context that ends after the first look at it, and whose channel nobody has looked at yet.
type endsUnnoticed struct {
	context.Context
	looks int
}

func (*endsUnnoticed) Done() <-chan struct{} { return nil }
func (c *endsUnnoticed) Err() error {
	if c.looks++; c.looks == 1 {
		return nil
	}
	return context.Canceled
}

// TestAFreeLockIsNotForACallThatIsOver (D-PROTO-8): the lock can become free just as the call ends. Then the call does
// not go on, and keeps no lock.
func TestAFreeLockIsNotForACallThatIsOver(t *testing.T) {
	documentHost(t, "")
	if release, err := lockHost(&endsUnnoticed{Context: t.Context()}, "local_document"); release != nil || status.Code(callerror.Answer(err)) != codes.Canceled {
		t.Fatalf("a call that is over gets the lock: %v", err)
	}
	over, stop := context.WithCancel(t.Context())
	stop()
	if release, err := lockHost(over, "never_made"); release != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("a call that is over: %v", err)
	}
	if state, err := storeroot.Dir(storeroot.RootState); err != nil {
		t.Error(err)
	} else if _, err := os.Stat(filepath.Join(state, "never_made.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a call that is over makes a lock: %v", err)
	}
	brief, end := context.WithTimeout(inTheProject(t), 5*time.Second)
	defer end()
	release, err := lockHost(brief, "local_document")
	if err != nil {
		t.Fatalf("the lock was kept: %v", err)
	}
	if err := release(); err != nil {
		t.Error(err)
	}
}

// endingKind is a kind whose call ends while it judges a node, and that stops with it.
type endingKind struct {
	pickyKind
	end func()
}

func (k endingKind) Validate(ctx context.Context, _ *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	k.end()
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

// TestAPutEndsWithItsCall (D-PROTO-8): the answer says that the call is over, whether its kind was judging the document
// then or not, and not that the document is wrong.
func TestAPutEndsWithItsCall(t *testing.T) {
	file := documentHost(t, "")
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	during, end := context.WithCancel(inTheProject(t))
	running(t, builtinCandy(t).Key, endingKind{end: end}, "kind:candy", "validate", "resolve")
	for _, when := range []string{"while its kind judges", "before"} {
		c.lasting(during)
		if _, err := c.put("mine: {description: d}\n", read); status.Code(err) != codes.Canceled {
			t.Errorf("a put of a call that ends %s: %v, want cancelled", when, err)
		}
		holds(t, file, "")
	}
}

// TestAHostWithoutALocalDocument: it reads as an empty one, and a put creates it for its owner alone.
func TestAHostWithoutALocalDocument(t *testing.T) {
	file := documentHost(t, "")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	c := aWriter(t)
	content, read, err := c.get()
	if err != nil || content != "" {
		t.Fatalf("get = %q, %v", content, err)
	}
	if _, err := c.put("driver: {}\n", read); err != nil {
		t.Fatal(err)
	}
	holds(t, file, "driver: {}\n")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the document has the mode %v, %v", info.Mode(), err)
	}
}

// TestALinkedLocalDocumentStaysLinked: a host that keeps its document elsewhere finds the change there.
func TestALinkedLocalDocumentStaysLinked(t *testing.T) {
	file := documentHost(t, "")
	kept := filepath.Join(t.TempDir(), "kept.yml")
	if err := os.Rename(file, kept); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, file); err != nil {
		t.Fatal(err)
	}
	c := aWriter(t)
	_, read, err := c.get()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.put("driver: {}\n", read); err != nil {
		t.Fatal(err)
	}
	holds(t, kept, "driver: {}\n")
	if target, err := os.Readlink(file); err != nil || target != kept {
		t.Errorf("the document links to %q, %v", target, err)
	}
}

// TestNoWriterLosesTheChangeOfAnother (D-PROTO-19): twenty commands at once each add a line, and each reads the
// document again when another one was first.
func TestNoWriterLosesTheChangeOfAnother(t *testing.T) {
	const writers = 20
	file := documentHost(t, "driver: {}\n")
	var all sync.WaitGroup
	for i := range writers {
		c := aWriter(t)
		all.Go(func() {
			for {
				content, read, err := c.get()
				if err != nil {
					t.Error(err)
					return
				}
				_, err = c.put(content+fmt.Sprintf("# web%d\n", i), read)
				if status.Code(err) == codes.Aborted {
					continue
				}
				if err != nil {
					t.Error(err)
				}
				return
			}
		})
	}
	all.Wait()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for i := range writers {
		if n := strings.Count(string(data), fmt.Sprintf("# web%d\n", i)); n != 1 {
			t.Errorf("the change of command %d is there %d times", i, n)
		}
	}
}
