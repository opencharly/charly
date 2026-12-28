package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/hostenv"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// commandSchema is the schema of the plugin that serves `command` in these tests.
var commandSchema = fstest.MapFS{"schema/command.cue": {Data: []byte("package schema\n\n#CommandCheck: string\n")}}

// stepping gives a command that has core run steps: core's host service for the plugin that serves the kind of `web`,
// in the project of web, a pod `app` and an import. The verb `command` is served by a plugin that runs its input in
// the venue core gives its check.
func stepping(t *testing.T) (*sdk.Executor, context.Context) {
	t.Helper()
	return steppingWith(t, func(verb pb.CharlyServer) pb.CharlyServer { return verb })
}

func steppingWith(t *testing.T, serving func(pb.CharlyServer) pb.CharlyServer) (*sdk.Executor, context.Context) {
	t.Helper()
	p, _ := loadOf(t, "web: {description: d, from: lib.base}\napp: {pod: {description: d, from: web}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	was := theProject.outcome.Swap(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(was) })

	asker := p.named["web"].Plugin
	asker.Provide = append(slices.Clone(asker.Provide), "subcommand:asker")
	knowCaller(t, asker)
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Method: opRun, Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(askerCall) })

	verb, err := p.servingIn(p.Scopes[0].Project, "verb:command")
	if err != nil {
		t.Fatal(err)
	}
	knowCaller(t, verb)
	verb.Module, verb.Provide = "example.com/command", []spec.Key{"verb:command"}
	instance, err := startBuiltin(t.Context(), verb, serving(sdk.NewVerbServer(verb.Module, commandSchema, "schema", "command", func(ctx context.Context, check *sdk.VerbCheck, script string) (spec.CheckOutput, error) {
		if code, ok := strings.CutPrefix(script, "end with "); ok {
			return spec.CheckOutput{}, callerror.Errorf(code, "the screen is off")
		}
		stdout, stderr, exit, err := check.Run(ctx, script)
		return spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr}, err
	})))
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

// toldVerb is the verb of these tests, and keeps what core tells it.
type toldVerb struct {
	pb.CharlyServer
	told *[]spec.CheckInput
}

func (v toldVerb) Check(ctx context.Context, in *pb.CheckInput) (*pb.CheckOutput, error) {
	var told spec.CheckInput
	if err := json.Unmarshal(in.GetCheck(), &told); err != nil {
		return nil, err
	}
	*v.told = append(*v.told, told)
	return v.CharlyServer.Check(ctx, in)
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
	unfit := aCheck("exit 3")
	unfit.SkipExit = &three
	unfit.On = &spec.CheckOn{Host: &struct{}{}} // where every step of a stage runs
	guarded := aRun("exit 1")
	guarded.Guard = &spec.Guard{Creates: file}
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{aRun("echo made > " + file), left, more, code, wrong, guarded, unfit}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outcomes(out), "passed passed failed passed failed passed skipped"; got != want {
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

// TestAParameterMayHaveTheNameOfAFactOfTheHost (D-FLOW-1, D-SCH-7): `$ARCH` is the parameter of the stage in the
// environment, and `${ARCH}` is what charly writes into the text.
func TestAParameterMayHaveTheNameOfAFactOfTheHost(t *testing.T) {
	host, ctx := stepping(t)
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Env: map[string]spec.Text{"ARCH": "of the stage"}, Step: []spec.Step{aCheck(`printf '%s, %s' "$ARCH" "${ARCH}"`)}})
	if want := "of the stage, " + runtime.GOARCH; err != nil || printed(out.Result[0]) != want {
		t.Errorf("%+v, %v, want %q", out.Result, err, want)
	}
}

// TestAVerbIsToldWhereItsStepRuns (D-VERB-9): the host venue and its system, the phase of a deployment check unless the
// step writes another it may have, the account the step names, and its own input alone.
func TestAVerbIsToldWhereItsStepRuns(t *testing.T) {
	var told []spec.CheckInput
	host, ctx := steppingWith(t, func(verb pb.CharlyServer) pb.CharlyServer { return toldVerb{verb, &told} })
	ready, as := aCheck("true"), aCheck("true")
	ready.Phase, as.RunAs = "ready", "somebody"
	if _, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{aCheck("true"), ready, as}}); err != nil {
		t.Fatal(err)
	}
	system, err := hostenv.DetectHostDistro()
	if err != nil {
		t.Fatal(err)
	}
	words := append(make([]spec.Name, 0, 1+len(system.IDLike)), spec.Name(system.ID))
	for _, word := range system.IDLike {
		words = append(words, spec.Name(word))
	}
	want := spec.CheckInput{Config: spec.Opaque{"command": "true"}, Phase: "deployment", Os: words, Dial_timeout: "3s",
		Venue: spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec", "copy", "log", "forward"}}}
	second, third := want, want
	second.Phase, third.Run_as = "ready", "somebody"
	if all := []spec.CheckInput{want, second, third}; !reflect.DeepEqual(told, all) {
		t.Errorf("told %+v\nwant %+v", told, all)
	}
}

// TestCharlyKnowsItsHost (D-SCH-7): the names charly substitutes in a step are what the host itself says.
func TestCharlyKnowsItsHost(t *testing.T) {
	venue, err := machineVenue(nil)
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"HOME": home, "ARCH": runtime.GOARCH}
	for name, command := range map[string][]string{"USER": {"id", "-un"}, "UID": {"id", "-u"}, "GID": {"id", "-g"}, "BUILD_ARCH": {"uname", "-m"}} {
		said, err := osexec.Command(command[0], command[1:]...).Output()
		if err != nil {
			t.Fatal(err)
		}
		want[name] = strings.TrimSpace(string(said))
	}
	if !maps.Equal(venue.variables, want) {
		t.Errorf("%v, want %v", venue.variables, want)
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
	if seen := out.Result[0].Observed; seen != nil {
		t.Errorf("a call that ended in an error observed %+v", seen)
	}
	if said := out.Result[0].Error; said != nil && said.Message != "the screen is off" {
		t.Errorf("the message of the plugin: %+v", said)
	}
}

// TestATryThatEndsInAnErrorObservesNothing: the first try of a check runs and does not match, and the second one is cut
// off. The verdict is that of the last.
func TestATryThatEndsInAnErrorObservesNothing(t *testing.T) {
	host, ctx := stepping(t)
	again := aCheck(fmt.Sprintf("test -e %[1]s && sleep 30; touch %[1]s; exit 3", filepath.Join(t.TempDir(), "tried")))
	again.Timeout, again.Retry = "1s", &spec.Retry{Attempt: 2, Interval: "1ms"}
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{again}})
	if err != nil || outcomes(out) != "failed" {
		t.Fatalf("%+v, %v", out.Result, err)
	}
	if verdict := out.Result[0]; verdict.Observed != nil || verdict.Error == nil || verdict.Error.Code != "deadline" {
		t.Errorf("observed %+v, error %+v", verdict.Observed, verdict.Error)
	}
}

// TestOnlyAShellReadsANameCharlyDoesNotGive (D-SCH-7, D-LAW-5): in the input of another verb it is refused.
func TestOnlyAShellReadsANameCharlyDoesNotGive(t *testing.T) {
	given := map[string]string{"HOME": "/home/me"}
	for name, c := range map[string]struct {
		step spec.Step
		want []string
	}{
		"the command of a run step": {aRun("echo ${MINE}"), nil},
		"the command of a check":    {aCheck("echo ${MINE}"), nil},
		"a name charly gives":       {spec.Step{Check: "c", Verb: "file", Input: map[string]any{"path": "${HOME}/x"}}, nil},
		"the input of another verb": {spec.Step{Check: "c", Verb: "file", Input: map[string]any{"path": "${MINE}/x"}}, []string{"MINE"}},
		"the account of a run step": {spec.Step{Run: "r", Command: "true", RunAs: "${MINE}"}, []string{"MINE"}},
		"the timeout of a run step": {spec.Step{Run: "r", Command: "echo ${OTHER}", Timeout: "${MINE}"}, []string{"MINE"}},
	} {
		if got := namesNothingGives(c.step, given); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// TestAStepThatDidNotRunSaysSo: the call of the command ends during the second of four steps (D-PROTO-15). The answer
// reaches a caller that keeps its request open past the end of its call.
func TestAStepThatDidNotRunSaysSo(t *testing.T) {
	host, ctx := stepping(t)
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
	out, err := host.Step(ctx, spec.StepInput{Node: "web", Step: []spec.Step{aCheck("true"), aCheck("touch " + started + "; sleep 30"), aCheck("true"), aRun("true")}})
	if err != nil || outcomes(out) != "passed failed skipped skipped" {
		t.Fatalf("%+v, %v", out.Result, err)
	}
	for _, verdict := range out.Result[2:] {
		if !strings.HasPrefix(string(verdict.Message), "not run: ") {
			t.Errorf("step %d says %q", verdict.Step, verdict.Message)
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
		"no node of the call":      {"elsewhere", aCheck("true"), []string{"not_found", "elsewhere"}},
		"a deployment":             {"app", aCheck("true"), []string{"unavailable", "the venue of the deployment app"}},
		"a node of another kind":   {"lib.base", aCheck("true"), []string{"unavailable", "source"}},
		"a harness step":           {"web", spec.Step{HarnessRun: "do it"}, []string{"unavailable", "step 2", "harness"}},
		"a render":                 {"web", spec.Step{Run: "r", Render: &spec.Render{Schema: "s", RenderFields: spec.RenderFields{Config: spec.Opaque{}, Out: "/x"}}, Guard: &spec.Guard{Unless: "false"}}, []string{"unavailable", "step 2", "`render:`"}},
		"a check on another node":  {"web", with(func(s *spec.Step) { s.On = &spec.CheckOn{Node: "app"} }), []string{"unavailable", "step 2", "another node"}},
		"an input of another form": {"web", with(func(s *spec.Step) { s.Input = 7 }), []string{"invalid", "step 2"}},
		"a name nothing gives":     {"web", spec.Step{Check: "c", Verb: "kernel.kernel_param", Input: map[string]any{"name": "${NOBODY}"}}, []string{"invalid", "step 2", "nothing gives ${NOBODY}"}},
		"a verb nobody serves":     {"web", with(func(s *spec.Step) { s.Verb = "comand" }), []string{"invalid", "step 2"}},
	} {
		_, err := host.Step(ctx, spec.StepInput{Node: c.node, Step: []spec.Step{aRun("touch " + file), c.last}})
		for _, says := range c.says {
			if err == nil || !strings.Contains(err.Error(), says) {
				t.Errorf("%s: %v, want %q in it", name, err, says)
			}
		}
	}
	for _, name := range []string{"CHARLY_BIN", "CHARLY_VERSION"} {
		in := spec.StepInput{Node: "web", Step: []spec.Step{aRun("touch " + file)}, Env: map[string]spec.Text{name: "x"}}
		if _, err := host.Step(ctx, in); err == nil || !strings.Contains(err.Error(), "invalid") || !strings.Contains(err.Error(), name) {
			t.Errorf("the variable %s of a request: %v", name, err)
		}
	}
	asked := spec.StepInput{Node: "web", Step: []spec.Step{aRun("touch " + file)}}
	if _, err := host.Step(inCall(madeUpCall), asked); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("a call core did not make: %v", err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a request that was refused ran a step")
	}
	load, err := theProject.valid("step")
	if err != nil {
		t.Fatal(err)
	}
	by := withHostCaller(t.Context(), load.named["web"].Plugin.Key)
	if _, err := hostStepRow(by, []byte(`{"node":"web","step":{}}`), fmt.Appendf(nil, `{"call_id":%q}`, askerCall)); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("a request of another form: %v", err)
	}
}

// TestTheStepsOfALocalNodeRun (D-ROLE-7): the nodes of a call are those of its project, then those of the local document.
func TestTheStepsOfALocalNodeRun(t *testing.T) {
	file := documentHost(t, "mine: {description: d}\n")
	pickyCandies(t)
	host, ctx := stepping(t)
	asked := spec.StepInput{Node: "mine", Step: []spec.Step{aCheck("true")}}
	if out, err := host.Step(ctx, asked); err != nil || outcomes(out) != "passed" {
		t.Errorf("%+v, %v", out.Result, err)
	}
	if err := os.WriteFile(file, []byte("mine: {desc: d}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Step(ctx, asked); err == nil || !strings.Contains(err.Error(), "the local document does not load") {
		t.Errorf("a local document that does not load: %v", err)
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
