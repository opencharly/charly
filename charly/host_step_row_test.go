package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// commandSchema is the schema of the plugin that serves `command` in these tests.
var commandSchema = fstest.MapFS{"schema/command.cue": {Data: []byte("package schema\n\n#CommandCheck: string\n")}}

// stepping gives a command that has core run steps: core's host service for the plugin that serves the kind of `web`,
// in the project of web, a pod `app` and an import. The verb `command` is served by a plugin that runs its input in
// the venue core gives its check.
func stepping(t *testing.T) (*sdk.Executor, context.Context) {
	t.Helper()
	p, _ := loadOf(t, "web: {description: d, from: lib.base}\napp: {pod: {description: d, from: web}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	was := theProject.outcome.Swap(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(was) })

	asker := p.named["web"].Plugin
	asker.Provide = append(slices.Clone(asker.Provide), "subcommand:asker")
	asker.Rows = []spec.Word{"step"}
	knowCaller(t, asker)
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(askerCall) })

	verb, err := p.servingIn(p.Scopes[0].Project, spec.WordUse{Class: "verb", Word: "command"})
	if err != nil {
		t.Fatal(err)
	}
	knowCaller(t, verb)
	verb.Module, verb.Provide = "example.com/command", []spec.Key{"verb:command"}
	instance, err := startBuiltin(t.Context(), verb, sdk.NewVerbServer(verb.Module, commandSchema, "schema", "command", func(ctx context.Context, check *sdk.VerbCheck, script string) (spec.CheckOutput, error) {
		if code, ok := strings.CutPrefix(script, "end with "); ok {
			return spec.CheckOutput{}, callerror.Errorf(code, "the screen is off")
		}
		stdout, stderr, exit, err := check.Run(ctx, script)
		return spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr}, err
	}))
	if err != nil {
		t.Fatal(err)
	}
	runs(t, verb.Key, instance)
	return sdk.NewInProcExecutor(overSocket(t, coreHostServerFor(asker.Key)), ""), inCall(askerCall)
}

// inCall is the context in which the plugin asks core for something for a call.
func inCall(id string) context.Context {
	return sdk.ContextWithCallHeader(context.Background(), fmt.Appendf(nil,
		`{"call_id":%q,"key":"subcommand:asker","project":"sha256:%064d","deadline":"60s","grace":"10s"}`, id, 0))
}

func aCheck(command string) spec.Step { return spec.Step{Check: "c", Verb: "command", Input: command} }

func aRun(command string) spec.Step {
	return spec.Step{Run: "r", Command: command, Guard: &spec.Guard{Unless: "false"}}
}

// printed is what the check of a verdict printed, and says so when nothing was observed.
func printed(verdict spec.StepVerdict) string {
	if verdict.Observed == nil {
		return "(no observation)"
	}
	return verdict.Observed.Stdout
}

func outcomes(out spec.StepOutput) string {
	var words []string
	for i, verdict := range out.Result {
		if int(verdict.Step) != i+1 {
			words = append(words, fmt.Sprintf("at %d:", verdict.Step))
		}
		words = append(words, verdict.Outcome)
	}
	return strings.Join(words, " ")
}

// TestACommandHasCoreRunItsSteps (D-PROTO-15): each step has its verdict, in order. A run step acts, a check observes
// what it left, and core compares what the verb reports (D-ROLE-5, D-VENUE-5).
func TestACommandHasCoreRunItsSteps(t *testing.T) {
	host, ctx := stepping(t)
	file, three := t.TempDir()+"/made", 3
	left, more, code, wrong := aCheck("cat "+file), aCheck("cat "+file), aCheck("exit 3"), aCheck("exit 3")
	left.Stdout, more.Stdout, code.ExitStatus = &spec.Matcher{Op: "contains", Text: "made"}, &spec.Matcher{Op: "contains", Text: "more"}, &three
	guarded := aRun("exit 1")
	guarded.Guard = &spec.Guard{Creates: file}
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{aRun("echo made > " + file), left, more, code, wrong, guarded}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outcomes(out), "passed passed failed passed failed passed"; got != want {
		t.Fatalf("%s, want %s: %+v", got, want, out.Result)
	}
	if got := printed(out.Result[1]); got != "made\n" {
		t.Errorf("the check observed %q", got)
	}
	if last := out.Result[5].Observed; last != nil {
		t.Errorf("a run step observes nothing, and says %+v", last)
	}
	for i, says := range map[int]string{2: "more", 4: "exit=3"} {
		if message := string(out.Result[i].Message); !strings.Contains(message, says) {
			t.Errorf("step %d failed with %q, want %q in it", i+1, message, says)
		}
	}
}

// TestAStepHasTheVariablesOfItsStage: a run step and a check have those the request gives and those of core, as
// environment. Charly's own names are substituted in the text, and every other name is the shell's (D-SCH-7).
func TestAStepHasTheVariablesOfItsStage(t *testing.T) {
	host, ctx := stepping(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	value := `it's a "secret" ${HOME}`
	want := fmt.Sprintf("[%s][%s][%s][unset]", value, home, CharlyVersion())
	command := `HOME=/elsewhere; printf '[%s]' "${API_KEY}" "${HOME}" "$CHARLY_VERSION" "${NOT_THERE:-unset}"; test -x "$CHARLY_BIN"`
	file := t.TempDir() + "/seen"
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Env: map[string]spec.Text{"API_KEY": spec.Text(value)}, Step: []spec.Step{
		aRun("{ " + command + "; } > " + file), aCheck("cat " + file), aCheck(command),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, verdict := range out.Result[1:] {
		if verdict.Outcome != "passed" || printed(verdict) != want {
			t.Errorf("step %d %s: %q, want %q; %s", verdict.Step, verdict.Outcome, printed(verdict), want, verdict.Message)
		}
	}
}

// TestAStepEndsAloneAtItsTimeout: the steps after it run (D-PROTO-8).
func TestAStepEndsAloneAtItsTimeout(t *testing.T) {
	host, ctx := stepping(t)
	slowRun, slowCheck := aRun("sleep 30"), aCheck("sleep 30")
	slowRun.Timeout, slowCheck.Timeout = "200ms", "200ms"
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{slowRun, slowCheck, aCheck("true")}})
	if err != nil || outcomes(out) != "failed failed passed" {
		t.Fatalf("%+v, %v", out.Result, err)
	}
	for _, verdict := range out.Result[:2] {
		if !strings.Contains(string(verdict.Message), "timeout of 200ms") {
			t.Errorf("step %d: %s", verdict.Step, verdict.Message)
		}
	}
}

// TestAStepSaysTheErrorItsCallEndedIn, and one that ran and did not match has none: only the second may be tried again
// (D-FLOW-1).
func TestAStepSaysTheErrorItsCallEndedIn(t *testing.T) {
	host, ctx := stepping(t)
	slow := aCheck("sleep 30")
	slow.Timeout = "200ms"
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{
		aCheck("end with unavailable"), aCheck("end with invalid"), aCheck("exit 3"), slow, aRun("exit 1"), aCheck("true"),
	}})
	if err != nil || outcomes(out) != "failed failed failed failed failed passed" {
		t.Fatalf("%+v, %v", out.Result, err)
	}
	for i, want := range []string{"unavailable", "invalid", "", "deadline", "", ""} {
		verdict, code := out.Result[i], ""
		if verdict.Error != nil {
			code = verdict.Error.Code
		}
		if code != want {
			t.Errorf("step %d: %+v, want the code %q", i+1, verdict.Error, want)
		}
	}
	if said := out.Result[0].Error; said != nil && said.Message != "the screen is off" {
		t.Errorf("the message of the plugin: %+v", said)
	}
}

// TestAStepThatDidNotRunSaysSo: the call of the command ends during the second of four steps (D-PROTO-15).
func TestAStepThatDidNotRunSaysSo(t *testing.T) {
	stepping(t)
	started := t.TempDir() + "/started"
	call, end := context.WithCancel(inTheProject(t))
	defer end()
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: call})
	go func() {
		for call.Err() == nil {
			if _, err := os.Stat(started); err == nil {
				end()
			}
		}
	}()
	project, err := theProject.valid("step")
	if err != nil {
		t.Fatal(err)
	}
	payload := fmt.Appendf(nil, `{"node":"web","step":[{"check":"a","command":"true"},{"check":"b","command":"touch %s; sleep 30"},{"check":"c","command":"true"},{"check":"d","command":"true"}]}`, started)
	reply, err := hostStepRow(withHostCaller(t.Context(), project.named["web"].Plugin.Key), payload, fmt.Appendf(nil, `{"call_id":%q}`, askerCall))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"step":1,"outcome":"passed"`, `"step":2,"outcome":"failed"`, `"step":3,"outcome":"skipped","message":"not run: `, `"step":4,"outcome":"skipped","message":"not run: `} {
		if !strings.Contains(string(reply), want) {
			t.Errorf("no %s in %s", want, reply)
		}
	}
}

// TestAStepRequestIsRefusedBeforeAStepRuns: for a caller, a node or a step that core cannot run it for.
func TestAStepRequestIsRefusedBeforeAStepRuns(t *testing.T) {
	host, ctx := stepping(t)
	file := filepath.Join(t.TempDir(), "ran")
	with := func(change func(*spec.Step)) spec.Step {
		step := aCheck("true")
		change(&step)
		return step
	}
	for name, c := range map[string]struct {
		node spec.Ref
		last spec.Step
		says []string
	}{
		"no node of the project":   {"elsewhere", aCheck("true"), []string{"denied", "elsewhere"}},
		"a deployment":             {"app", aCheck("true"), []string{"unavailable", "app"}},
		"a node of another kind":   {"lib.base", aCheck("true"), []string{"denied", "source"}},
		"a harness step":           {"web", spec.Step{HarnessRun: "do it"}, []string{"unavailable", "step 2", "harness"}},
		"a check on another node":  {"web", with(func(s *spec.Step) { s.On = &spec.CheckOn{Node: "app"} }), []string{"unavailable", "step 2", "another node"}},
		"an input of another form": {"web", with(func(s *spec.Step) { s.Input = 7 }), []string{"invalid", "step 2"}},
		"a verb nobody serves":     {"web", with(func(s *spec.Step) { s.Verb = "comand" }), []string{"invalid", "step 2"}},
	} {
		_, err := host.Step(ctx, spec.StepInput{Node: c.node, Step: []spec.Step{aRun("touch " + file), c.last}})
		for _, says := range c.says {
			if err == nil || !strings.Contains(err.Error(), says) {
				t.Errorf("%s: %v, want %q in it", name, err, says)
			}
		}
	}
	recordCoreCall(otherCall, hostCoreCall{Key: "kind:candy", Method: "build", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(otherCall) })
	for name, call := range map[string]string{"a call that runs no command": otherCall, "a call core did not make": madeUpCall} {
		if _, err := host.Step(inCall(call), spec.StepInput{Node: "web", Step: []spec.Step{aRun("touch " + file)}}); err == nil || !strings.Contains(err.Error(), "denied") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a request that was refused ran a step")
	}
}

// TestLanesRunTheirStepsAtOnce: requests of one call are served together, each with its own variables.
func TestLanesRunTheirStepsAtOnce(t *testing.T) {
	host, ctx := stepping(t)
	var lanes sync.WaitGroup
	for lane := range 8 {
		lanes.Go(func() {
			want := fmt.Sprint("lane ", lane)
			out, err := host.Step(ctx, spec.StepInput{Node: "web", Env: map[string]spec.Text{"LANE_ITEM": spec.Text(want)}, Step: []spec.Step{aCheck(`printf %s "$LANE_ITEM"`)}})
			if err != nil || outcomes(out) != "passed" || printed(out.Result[0]) != want {
				t.Errorf("%s: %+v, %v", want, out.Result, err)
			}
		})
	}
	lanes.Wait()
}

// TestOnlyTheVenueOfACallRunsItsCommands (D-ROLE-7, D-VENUE-5): a check has the venue it observes, and no other.
func TestOnlyTheVenueOfACallRunsItsCommands(t *testing.T) {
	permitProject(t)
	look := servingPlugin{Key: "look@v1", Provide: []spec.Key{"verb:look"}}
	ctx, header := asking(t, look, "verb:look", "web")
	call := hostCoreCall{Key: "verb:look", Method: opCheck, Identity: "web",
		Context: inVenue(inTheProject(t), "web", specexec.ShellExecutor{MachineVenue: true})}
	recordCoreCall(t.Name()+"/look@v1/verb:look", call)
	for _, identity := range []spec.Ref{"", "web"} {
		if _, venue, err := hostVenue(ctx, identity, header); err != nil || venue != nil && venue.Kind() != "host" {
			t.Errorf("%q: %v, %v", identity, venue, err)
		}
	}
	if _, _, err := hostVenue(ctx, "host", header); err == nil {
		t.Error("a check runs a command in a venue it does not observe")
	}
	if call.heldVenue("web") == nil || call.heldVenue("app") != nil {
		t.Error("the venue of web is the one of another node, or of none")
	}
}
