package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
	argument: {
		// What to look at.
		what!: schema.#Name
		// How close.
		near: *3 | int
		// Say more.
		loud?: bool
	}
}

// Work with parts.
#PartSubcommand: schema.#CommandTable & {
	// Every part.
	list: {deadline: "1m", argument: {}}
	// One more part.
	add: {deadline: "1m", rest: "name", argument: {
		// Its names.
		name!: [...string]
	}}
}

// The old way.
#OldSubcommand: {
	// Its words.
	args!: [...string]
}
`

// askingForCommands is askingIn in a project whose built-in plugin x serves the commands x, x.part and x.old.
func askingForCommands(t *testing.T) (pb.CharlyClient, context.Context, string) {
	t.Helper()
	_, ctx := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n", "sub/charly.yml": "repo: acme/sub\n"})
	knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}, Rows: []spec.Word{"get", "run"}})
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
	was := thisProject
	thisProject = func() (*projectRegistry, error) { return project, nil }
	t.Cleanup(func() { thisProject = was })
	return overSocket(t, coreHostServerFor("plugin-asker")), ctx, dir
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
		got = append(got, strings.Join([]string{string(r.Namespace), string(r.Word), string(r.Path), string(r.Summary), string(r.Description), r.Deadline}, "|"))
	}
	want := []string{
		"|x||Look at things.|Look at things.|2m0s",
		"x|old||The old way.|The old way.|" + openDeadline.String(),
		"x|part|add|Work with parts.|One more part.|1m0s",
		"x|part|list|Work with parts.|Every part.|1m0s",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	look := value.Command[0]
	properties := look.Argument["properties"].(map[string]any)
	near := properties["near"].(map[string]any)
	if !look.Mutates || value.Command[1].Mutates || !slices.Equal(look.Place, []spec.ArgumentName{"what"}) || value.Command[2].Rest != "name" {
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
	thisProject = func() (*projectRegistry, error) { return nil, errors.New("it is broken") } // askingForCommands puts it back
	made, _ := exec.CallHeaderFromContext(ctx)
	plugin := &recordingCommand{}
	builtinPlugins = []builtinPlugin{builtinCommand("y")}
	builtinPlugins[0].Tree = filesOf(withCommands("// It.\n#YSubcommand: schema.#CommandRow & {deadline: \"1m\", argument: {}}\n", "y:\n  module: example.com/y\n  provide: {subcommand: {y: {}}}\n"))
	running(t, "github.com/opencharly/plugin-y@b0", overSocket(t, plugin), "subcommand:y", "run")
	if _, err := started(t, client, made, "subcommand:y", `{"config":{},"directory":"`+dir+`"}`); err != nil || plugin.runs.Load() != 1 {
		t.Errorf("%v, after %d runs", err, plugin.runs.Load())
	}
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	if answer, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header}); err != nil || !strings.Contains(string(answer.GetGet()), `"word":"y"`) {
		t.Errorf("%s, %v", answer.GetGet(), err)
	}
}

// TestACommandThatCannotBeReadIsNamed: a list without it would hide that it is there.
func TestACommandThatCannotBeReadIsNamed(t *testing.T) {
	broken := servingPlugin{Key: "plugin-y", Tree: filesOf(withCommands("#YSubcommand: {}\n", ""))}
	_, err := commandReports(t.Context(), map[string]commandServing{
		"y":    {Plugin: broken},
		"port": {Err: errors.New("resolves to a@1 and a@2")},
	})
	if err == nil || !strings.Contains(err.Error(), `"port" resolves to a@1 and a@2`) || !strings.Contains(err.Error(), `command "y"`) {
		t.Errorf("%v", err)
	}
}

// TestOnlyAPluginThatListsTheRowsUsesThem (D-ROLE-7): the asker lists neither `get` nor `run`.
func TestOnlyAPluginThatListsTheRowsUsesThem(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"subcommand:asker"}})
	made, _ := exec.CallHeaderFromContext(ctx)
	header, err := json.Marshal(made)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(t.Context(), &pb.GetInput{Get: []byte(`{"command":{}}`), HeaderJson: header}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("get: %v", err)
	}
	if _, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`); status.Code(err) != codes.PermissionDenied {
		t.Errorf("run: %v", err)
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
	if err := stream.Send(&pb.TerminalFrame{InputJson: []byte(request), HeaderJson: header}); err != nil {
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
// and the root of the project of its directory; what it says and its status come back, and what is sent reaches it.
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
		`{"resize":{"height":24,"width":80}}`, `{"chunk":{"stream":"stdin","data":"aW4="}}`)
	if err != nil || out != `{"chunk":{"stream":"stdout","data":"b3V0"}}{"chunk":{"stream":"stderr","data":"ZXJy"}}{"exit":{"exit_status":3}}` {
		t.Errorf("%s, %v", out, err)
	}
	want := `{"config":{"loud":false,"near":9007199254740993,"what":"web"},"directory":"` + dir + `/sub","repo_root":"` + dir + `/sub","format":"json"}`
	if !sameJSON(t, string(first.GetInputJson()), want) {
		t.Errorf("the command got %s\nwant %s", first.GetInputJson(), want)
	}
	if !slices.Contains(got, `{"resize":{"height":24,"width":80}}`) || !slices.Contains(got, `{"chunk":{"stream":"stdin","data":"aW4="}}`) {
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
	for _, frame := range []string{`{"exit":{"exit_status":0}}`, `{"chunk":{"stream":"stdout","data":"b3V0"}}`, `{}`, `no JSON`} {
		_, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`, frame)
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), frame) {
			t.Errorf("%s: %v", frame, err)
		}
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
		{made: made, key: "subcommand:y", request: `{}`, code: codes.NotFound, err: `no plugin serves the command "y"`},
		{made: made, key: "verb:x", request: `{}`, code: codes.InvalidArgument, err: "verb:x is the key of no command"},
		{made: other, key: "subcommand:x.part", request: `{"list":{}}`, code: codes.PermissionDenied, err: "does not serve"},
	} {
		before := plugin.runs.Load()
		_, err := started(t, client, c.made, c.key, `{"config":`+c.request+`,"directory":"`+dir+`"}`)
		if status.Code(err) != c.code || c.err != "" && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s %s: %v, want %s %q", c.key, c.request, err, c.code, c.err)
		}
		if ran := plugin.runs.Load() - before; (ran == 1) != (c.code == codes.OK) {
			t.Errorf("%s %s: it ran %d times", c.key, c.request, ran)
		}
		if c.code != codes.OK {
			continue
		}
		var in struct{ Config json.RawMessage }
		if err := json.Unmarshal(plugin.first.Load().GetInputJson(), &in); err != nil || !sameJSON(t, string(in.Config), c.config) {
			t.Errorf("%s %s: it got %s, %v", c.key, c.request, in.Config, err)
		}
	}
	if _, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]}}`); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a request without a directory: %v", err)
	}
}

// TestAStartedCommandEndsWithTheCallThatAskedForIt (D-PROTO-8): its own deadline is later.
func TestAStartedCommandEndsWithTheCallThatAskedForIt(t *testing.T) {
	client, ctx, dir := askingForCommands(t)
	made, _ := exec.CallHeaderFromContext(ctx)
	ended := make(chan struct{})
	running(t, "github.com/opencharly/plugin-x@b0", overSocket(t, streamServer{run: func(stream pb.Charly_RunServer) error {
		<-stream.Context().Done()
		close(ended)
		return stream.Context().Err()
	}}), "subcommand:old", "run")
	call, over := context.WithTimeout(t.Context(), time.Second)
	defer over()
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: call})
	if _, err := started(t, client, made, "subcommand:x.old", `{"config":{"args":[]},"directory":"`+dir+`"}`); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("%v, want the end of the call", err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("the command went on")
	}
}
