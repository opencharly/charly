package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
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
	aStateRoot(t)
	p, _ := loadOf(t, "web: {description: d, from: lib.base, provide: {endpoint: {page: {port: 8080, protocol: http, path: /x}, api: {port: 7070, host: api.example.com}}}}\nguide: {doc: {}}\ntool: {description: d}\n"+
		"app: {pod: {description: d, from: web, den: {pod: {description: d, from: web}}}, inner: {pod: {description: d, from: web}}}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	was := theProject.outcome.Swap(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(was) })

	asker := p.named["web"].Plugin
	asker.Provide = append(slices.Clone(asker.Provide), "subcommand:asker")
	knowCaller(t, asker)
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Context: inTheProject(t)})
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
		if at, ok := strings.CutPrefix(script, "give up on "); ok {
			return spec.CheckOutput{}, giveUp(ctx, check, at)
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

// giveUp has core run a command that would last for ever, and ends the request for it once it runs. The command holds the
// pipe open. When that closes while the call of the verb goes on, the file at.ended says so.
func giveUp(ctx context.Context, check *sdk.VerbCheck, pipe string) error {
	request, end := context.WithCancel(ctx)
	defer end()
	go func() { _, _, _, _ = check.Run(request, "exec 3>"+pipe+"; echo up >&3; exec sleep 1000") }()
	held, err := os.Open(pipe) // waits for the command
	if err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	if _, err := bufio.NewReader(held).ReadString('\n'); err != nil {
		return err
	}
	end()
	if _, err := io.Copy(io.Discard, held); err != nil || ctx.Err() != nil {
		return errors.Join(err, ctx.Err())
	}
	return os.WriteFile(pipe+".ended", nil, 0o600)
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
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{aRun("echo made > " + file), left, more, code, wrong, guarded, unfit}})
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
// environment. Charly's own names are substituted in the text, and every other name is the shell's (D-SCH-14).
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
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Env: map[string]spec.Text{"API_KEY": spec.Text(value)}, Step: []spec.Step{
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

// TestAParameterMayHaveTheNameOfAFactOfTheHost (D-FLOW-1, D-SCH-14): `$ARCH` is the parameter of the stage in the
// environment, and `${ARCH}` is what charly writes into the text.
func TestAParameterMayHaveTheNameOfAFactOfTheHost(t *testing.T) {
	host, ctx := stepping(t)
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Env: map[string]spec.Text{"ARCH": "of the stage"}, Step: []spec.Step{aCheck(`printf '%s, %s' "$ARCH" "${ARCH}"`)}})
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
	if _, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{aCheck("true"), ready, as}}); err != nil {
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

// TestCharlyKnowsItsHost (D-SCH-14): the names charly substitutes in a step are what the host itself says.
func TestCharlyKnowsItsHost(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	profile := filepath.Join(home, "config/charly/env.d/a.env")
	says := func(text string) {
		if err := errors.Join(os.MkdirAll(filepath.Dir(profile), 0o700), os.WriteFile(profile, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	says("MODE=fast\necho MODE=slow\nprintf hello\n") // what it prints is no answer
	venue, err := machineVenue(t.Context(), map[string]spec.Text{"HOME": "/of/a/stage"})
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
	if said, _, _, err := venue.executor.RunCapture(t.Context(), `echo " in $MODE"`); err != nil || !strings.HasSuffix(said, " in fast\n") {
		t.Errorf("a command of the host has not what its profile sets: %q, %v", said, err)
	}
	says("exit 3\n")
	if _, err := machineVenue(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "the host: it does not say what it is: exit 3") {
		t.Errorf("a host that does not answer: %v", err)
	}
}

// saysSo is an executor whose every command prints the same and ends the same way.
type saysSo struct {
	spec.DeployExecutor
	text string
	exit int
	err  error
}

func (s saysSo) RunCapture(context.Context, string) (string, string, int, error) {
	return s.text, "", s.exit, s.err
}

// TestTheWordsOfAVenue (D-SCH-14, D-VERB-9): the name of the processor, and the words of the system, most specific first.
func TestTheWordsOfAVenue(t *testing.T) {
	const start = "\n" + venueAnswers + "\n"
	for name, c := range map[string]struct {
		text, arch string
		os         []spec.Name
	}{
		"a word that no document can write": {start + "BUILD_ARCH=x86_64\n" + venueSystem + "\nID=sles_sap\nID_LIKE=\"sles suse\"\n", "amd64", []spec.Name{"sles", "suse"}},
		"a derived system":                  {start + "BUILD_ARCH=x86_64\n" + venueSystem + "\nNAME=x\nID_LIKE='arch linux'\nID=\"cachy\"\n", "amd64", []spec.Name{"cachy", "arch", "linux"}},
		"one without a file":                {start + "BUILD_ARCH=armv7l\n" + venueSystem + "\n", "arm", nil},
		"an older processor":                {"hello" + start + "BUILD_ARCH=armv6l\n" + venueSystem + "\nID=debian\n", "arm", []spec.Name{"debian"}},
		"no name for it":                    {start + "BUILD_ARCH=sparc\n" + venueSystem + "\nID=debian\n", "", []spec.Name{"debian"}},
	} {
		venue := &stepVenue{executor: saysSo{text: c.text}}
		if err := venue.observe(t.Context()); err != nil || venue.variables["ARCH"] != c.arch || !slices.Equal(venue.os, c.os) {
			t.Errorf("%s: %v, %v, %v", name, venue.variables, venue.os, err)
		}
	}
	unreachable := errors.New("nobody there")
	if err := (&stepVenue{executor: saysSo{err: unreachable}}).observe(t.Context()); !errors.Is(err, unreachable) {
		t.Errorf("a venue nobody reaches: %v", err)
	}
	whole := start + "HOME=/x\n" + venueSystem + "\n"
	for _, no := range []saysSo{{text: ""}, {text: strings.TrimPrefix(whole, start)}, {text: start + "HOME=/x\n"}, {text: whole, exit: 1}} {
		if err := (&stepVenue{executor: no}).observe(t.Context()); err == nil {
			t.Errorf("%+v is taken for an answer", no)
		}
	}
}

// TestWhereAVenueSaysItsSystem (os-release(5)): the file in /etc, or else the one in /usr/lib, or none. One that nobody
// may read is an error.
func TestWhereAVenueSaysItsSystem(t *testing.T) {
	root := t.TempDir()
	if err := errors.Join(os.Mkdir(filepath.Join(root, "etc"), 0o700), os.MkdirAll(filepath.Join(root, "usr/lib"), 0o700)); err != nil {
		t.Fatal(err)
	}
	ask := func() (string, error) {
		script := strings.NewReplacer("/etc/", root+"/etc/", "/usr/lib/", root+"/usr/lib/").Replace(venueFacts)
		said, err := osexec.Command("sh", "-c", script).Output()
		_, system, _ := strings.Cut(string(said), venueSystem+"\n")
		return system, err
	}
	for _, c := range []struct{ file, want string }{{"", ""}, {"usr/lib/os-release", "ID=b\n"}, {"etc/os-release", "ID=a\n"}} {
		if c.file != "" {
			if err := os.WriteFile(filepath.Join(root, c.file), []byte(c.want), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := ask(); err != nil || got != c.want {
			t.Errorf("%q: %q, %v", c.file, got, err)
		}
	}
	at := filepath.Join(root, "etc/os-release")
	if err := errors.Join(os.Remove(at), os.Mkdir(at, 0o700)); err != nil { // cat fails on it for every account
		t.Fatal(err)
	}
	if got, err := ask(); err == nil {
		t.Errorf("a file that cannot be read: %q", got)
	}
}

// TestAStepEndsAloneAtItsTimeout: the steps after it run (D-PROTO-8).
func TestAStepEndsAloneAtItsTimeout(t *testing.T) {
	host, ctx := stepping(t)
	slowRun, slowCheck := aRun("sleep 30"), aCheck("sleep 30")
	slowRun.Timeout, slowCheck.Timeout = "200ms", "200ms"
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{slowRun, slowCheck, aCheck("true")}})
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
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{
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
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{again}})
	if err != nil || outcomes(out) != "failed" {
		t.Fatalf("%+v, %v", out.Result, err)
	}
	if verdict := out.Result[0]; verdict.Observed != nil || verdict.Error == nil || verdict.Error.Code != "deadline" {
		t.Errorf("observed %+v, error %+v", verdict.Observed, verdict.Error)
	}
}

// TestOnlyAShellReadsANameCharlyDoesNotGive (D-SCH-14, D-LAW-5): in the input of another verb it is refused.
func TestOnlyAShellReadsANameCharlyDoesNotGive(t *testing.T) {
	venue := &stepVenue{variables: map[string]string{"HOME": "/home/me"}, commands: map[string]string{"CHARLY_BIN": "/bin/charly"}}
	for name, c := range map[string]struct {
		step spec.Step
		want []string
	}{
		"the command of a run step": {aRun("echo ${MINE}"), nil},
		"the command of a check":    {aCheck("echo ${MINE}"), nil},
		"a variable of commands":    {aCheck("${CHARLY_BIN} version"), nil},
		"a name without a value":    {aCheck("echo ${ARCH} ${MINE}"), []string{"ARCH"}},
		"the same of a run step":    {aRun("echo ${ARCH} ${MINE}"), []string{"ARCH"}},
		"a name charly gives":       {spec.Step{Check: "c", Verb: "file", Input: map[string]any{"path": "${HOME}/x"}}, nil},
		"the input of another verb": {spec.Step{Check: "c", Verb: "file", Input: map[string]any{"path": "${MINE}/x"}}, []string{"MINE"}},
		"the account of a run step": {spec.Step{Run: "r", Command: "true", RunAs: "${MINE}"}, []string{"MINE"}},
		"the timeout of a run step": {spec.Step{Run: "r", Command: "echo ${OTHER}", Timeout: "${MINE}"}, []string{"MINE"}},
	} {
		if got := venue.namesNothingGives(c.step); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	for _, name := range []string{"HOME", "USER", "UID", "GID", "ARCH", "BUILD_ARCH", "CHARLY_BIN", "CHARLY_VERSION"} {
		if got := new(stepVenue).namesNothingGives(aCheck("echo ${" + name + "}")); !slices.Equal(got, []string{name}) {
			t.Errorf("%s has no value, and a shell reads it: %q", name, got)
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
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Context: call})
	go func() {
		for call.Err() == nil {
			if _, err := os.Stat(started); err == nil {
				end()
			}
		}
	}()
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{aCheck("true"), aCheck("touch " + started + "; sleep 30"), aCheck("true"), aRun("true")}})
	if err != nil || outcomes(out) != "passed failed skipped skipped" {
		t.Fatalf("%+v, %v", out.Result, err)
	}
	for _, verdict := range out.Result[2:] {
		if !strings.HasPrefix(string(verdict.Message), "not run: ") {
			t.Errorf("step %d says %q", verdict.Step, verdict.Message)
		}
	}
}

// TestACallThatEndsBeforeItsVenueAnswers (D-PROTO-15): the answer names every step.
func TestACallThatEndsBeforeItsVenueAnswers(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	otherMachine(t, map[string]string{"id": "touch " + started + "; exec sleep 30"})
	host, ctx, _ := inDeployment(t, boxVenue, "venue")
	call, end := context.WithCancel(inTheProject(t))
	defer end()
	recordCoreCall(askerCall, hostCoreCall{Key: "subcommand:asker", Context: call})
	go func() {
		for call.Err() == nil {
			if _, err := os.Stat(started); err == nil {
				end()
			}
		}
	}()
	out, err := host.Step(ctx, spec.StepInput{Node: "app", Step: []spec.Step{aCheck("true"), aRun("true")}})
	if err != nil || outcomes(out) != "skipped skipped" || !strings.HasPrefix(string(out.Result[0].Message), "not run: ") {
		t.Fatalf("%+v, %v", out.Result, err)
	}
}

// TestACheckOfADeploymentMayRunOnTheHost (D-VERB-3): with `on: {host: {}}`, and with the names and variables of there.
func TestACheckOfADeploymentMayRunOnTheHost(t *testing.T) {
	asked := otherMachine(t, map[string]string{"id": "echo 7", "uname": "echo sparc"})
	host, ctx, told := inDeployment(t, boxVenue, "venue")
	here := aCheck("echo ${HOME} ${ARCH} ${CHARLY_VERSION}")
	here.On = &spec.CheckOn{Host: &struct{}{}}
	out, err := host.Step(ctx, spec.StepInput{Node: "app", Step: []spec.Step{here, aCheck("echo ${HOME}")}})
	if err != nil || outcomes(out) != "passed passed" {
		t.Fatalf("%v, %+v", err, out)
	}
	if got, want := printed(out.Result[0]), fmt.Sprintln(os.Getenv("HOME"), runtime.GOARCH, CharlyVersion()); got != want {
		t.Errorf("on the host: %q, want %q", got, want)
	}
	if got := printed(out.Result[1]); got != "/home/guest\n" {
		t.Errorf("in the venue: %q", got)
	}
	if ran, err := os.ReadFile(asked); err != nil || string(ran) != "box\nbox\n" {
		t.Errorf("%q, %v: want the question and one step in the container", ran, err)
	}
	if (*told)[0].Venue["shell"] == nil || (*told)[1].Venue["container"] == nil {
		t.Errorf("the verb is told %+v", *told)
	}
}

// TestAVenueIsAskedOnlyForItsOwnSteps (D-VERB-3, D-VENUE-2): a check on the host needs nothing of the deployment's venue,
// and a step in the venue needs nothing of the host.
func TestAVenueIsAskedOnlyForItsOwnSteps(t *testing.T) {
	here := aCheck("echo here $LANE")
	here.On = &spec.CheckOn{Host: &struct{}{}}
	for what, venue := range map[string]string{
		"a venue without exec": `{"container":{"driver":"podman","name":"box"},"access":["copy"]}`,
		"a venue that is gone": boxVenue,
	} {
		otherMachine(t, map[string]string{"sh": "exit 125", "bash": "exit 125"})
		host, ctx, _ := inDeployment(t, venue, "venue")
		out, err := host.Step(ctx, spec.StepInput{Node: "app", Env: map[string]spec.Text{"LANE": "a"}, Step: []spec.Step{here}})
		if err != nil || outcomes(out) != "passed" || printed(out.Result[0]) != "here a\n" {
			t.Errorf("%s: %v, %+v", what, err, out)
		}
	}
	hostAsked := filepath.Join(t.TempDir(), "asked")
	otherMachine(t, map[string]string{"uname": "echo sparc"})
	podman, err := osexec.LookPath("podman")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(podman), "uname"), []byte("#!/bin/sh\ntouch "+hostAsked+"\necho x86_64\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	host, ctx, _ := inDeployment(t, boxVenue, "venue")
	if out, err := host.Step(ctx, spec.StepInput{Node: "app", Step: []spec.Step{aCheck("true")}}); err != nil || outcomes(out) != "passed" {
		t.Errorf("a step in the venue: %v, %+v", err, out)
	}
	if _, err := os.Stat(hostAsked); err == nil {
		t.Error("the host is asked for a step in the venue")
	}
	here.Input = "true"
	if out, err := host.Step(ctx, spec.StepInput{Node: "app", Step: []spec.Step{here}}); err != nil || outcomes(out) != "passed" {
		t.Errorf("a step on the host: %v, %+v", err, out)
	}
	if _, err := os.Stat(hostAsked); err != nil {
		t.Errorf("the host is not asked for a step on it: %v", err)
	}
}

// onNode is a check that runs in the venue of another node.
func onNode(node spec.Ref, command string) spec.Step {
	step := aCheck(command)
	step.On = &spec.CheckOn{Node: node}
	return step
}

// TestACheckMayRunOnAnotherNode (D-VERB-3): in the venue of the deployment it names, with the names of there, while the
// steps beside it run where the node of the request has them. A command there cannot be given the variables of a stage.
func TestACheckMayRunOnAnotherNode(t *testing.T) {
	asked := otherMachine(t, map[string]string{"id": "echo 7", "uname": "echo sparc"})
	host, ctx, told := inDeployment(t, boxVenue, "venue")
	in := spec.StepInput{Node: "guide", Step: []spec.Step{aCheck("echo ${HOME}"), onNode("app", "echo ${HOME}"), onNode("app", "true")}}
	out, err := host.Step(ctx, in)
	if err != nil || outcomes(out) != "passed passed passed" {
		t.Fatalf("%v, %+v", err, out)
	}
	if here, there := printed(out.Result[0]), printed(out.Result[1]); here != os.Getenv("HOME")+"\n" || there != "/home/guest\n" {
		t.Errorf("here %q, there %q", here, there)
	}
	if ran, err := os.ReadFile(asked); err != nil || string(ran) != "box\nbox\nbox\n" {
		t.Errorf("%q, %v: want one question and two checks in the container", ran, err)
	}
	if (*told)[0].Venue["shell"] == nil || (*told)[1].Venue["container"] == nil {
		t.Errorf("the verb is told %+v", *told)
	}
	in.Env = map[string]spec.Text{"LANE": "a"}
	if _, err := host.Step(ctx, in); err == nil || !strings.Contains(err.Error(), "invalid") || !strings.Contains(err.Error(), "the deployment app") || len(*told) != 3 {
		t.Errorf("with a variable: %v, and the verb was called %d times", err, len(*told))
	}
}

// TestAVerbIsToldTheEndpointsOfItsStack (D-VERB-9, D-CAP-8): in the venue at their own ports, and elsewhere none.
func TestAVerbIsToldTheEndpointsOfItsStack(t *testing.T) {
	otherMachine(t, map[string]string{"id": "echo 7", "uname": "echo sparc"})
	host, ctx, told := inDeployment(t, boxVenue, "venue")
	here := aCheck("true")
	here.On = &spec.CheckOn{Host: &struct{}{}}
	inside := map[string]spec.ResolvedEndpoint{"page": {Port: 8080, Transport: "tcp", Protocol: "http", Path: "/x", Host: "localhost"},
		"api": {Port: 7070, Transport: "tcp", Host: "api.example.com"}}
	for _, c := range []struct {
		what string
		node spec.Ref
		step spec.Step
		want map[string]spec.ResolvedEndpoint
	}{
		{"in the venue", "app", aCheck("true"), inside},
		{"on the host", "app", here, nil},
		{"on the same node by its name", "app", onNode("app", "true"), inside},
		{"on another node", "app", onNode("app.inner", "true"), nil},
		{"of a node that is no deployment", "guide", aCheck("true"), nil},
	} {
		*told = nil
		if out, err := host.Step(ctx, spec.StepInput{Node: c.node, Step: []spec.Step{c.step}}); err != nil || outcomes(out) != "passed" {
			t.Fatalf("%s: %v, %+v", c.what, err, out)
		}
		if got := (*told)[0].Endpoint; len(got)+len(c.want) > 0 && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
	}
}

// TestAStepRequestHasOnlyItsOwnFields (D-PROTO-6): core refuses a field that #StepInput or a step does not have, also one
// inside a field of the step.
func TestAStepRequestHasOnlyItsOwnFields(t *testing.T) {
	stepping(t)
	load, err := theProject.valid("step")
	if err != nil {
		t.Fatal(err)
	}
	client := overSocket(t, coreHostServerFor(load.named["web"].Plugin.Key))
	header := fmt.Appendf(nil, `{"call_id":%q,"key":"subcommand:asker","project":"sha256:%064d","deadline":"60s","grace":"10s"}`, askerCall, 0)
	for request, says := range map[string][]string{
		`{"node":"guide","step":[{"check":"c","command":"true"}]}`:                                      nil,
		`{"node":"guide","step":[{"check":"c","command":"true"}],"verbose":true}`:                       {"invalid", "method.step.input", "verbose"},
		`{"node":"guide","step":[{"check":"c","command":"true","comment":"x"}]}`:                        {"invalid", "step 1 of guide", "#DeploymentStep", "comment"},
		`{"node":"guide","step":[{"check":"c","command":"true","retry":{"attempt":1,"run_when":"x"}}]}`: {"invalid", "step 1 of guide", "#DeploymentStep"},
	} {
		_, err := client.Step(t.Context(), &pb.StepInput{Step: []byte(request), HeaderJson: header})
		err = callerror.Received(err, nil)
		if says == nil && err != nil {
			t.Errorf("a request of its form: %v", err)
		}
		for _, want := range says {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q in it", request, err, want)
			}
		}
	}
}

// TestACommandEndsWithTheRequestForIt (D-PROTO-8): a verb that ends its `exec` early ends the command, while its own call
// and the timeout of the step go on.
func TestACommandEndsWithTheRequestForIt(t *testing.T) {
	host, ctx := stepping(t)
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	step := aCheck("give up on " + pipe)
	step.Timeout = "20s"
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{step}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pipe + ".ended"); err != nil {
		t.Errorf("the command went on after the request for it: %+v", out.Result[0])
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
		"a harness step":           {"guide", spec.Step{HarnessRun: "do it"}, []string{"unavailable", "step 2", "harness"}},
		"a render":                 {"guide", spec.Step{Run: "r", Render: &spec.Render{Schema: "s", RenderFields: spec.RenderFields{Config: spec.Opaque{}, Out: "/x"}}, Guard: &spec.Guard{Unless: "false"}}, []string{"unavailable", "step 2", "`render:`"}},
		"a box":                    {"web", aCheck("true"), []string{"invalid", "web is a box", "check instances"}},
		"a source":                 {"lib.base", aCheck("true"), []string{"invalid", "a source"}},
		"a candy":                  {"tool", aCheck("true"), []string{"invalid", "a candy"}},
		"a check on no node":       {"guide", with(func(s *spec.Step) { s.On = &spec.CheckOn{Node: "nowhere"} }), []string{"not_found", "nowhere"}},
		"a check on a source":      {"guide", with(func(s *spec.Step) { s.On = &spec.CheckOn{Node: "lib.base"} }), []string{"invalid", "no deployment"}},
		"an input of another form": {"guide", with(func(s *spec.Step) { s.Input = 7 }), []string{"invalid", "step 2"}},
		"a name nothing gives":     {"guide", spec.Step{Check: "c", Verb: "kernel.kernel_param", Input: map[string]any{"name": "${NOBODY}"}}, []string{"invalid", "step 2", "nothing gives ${NOBODY}"}},
		"a verb nobody serves":     {"guide", with(func(s *spec.Step) { s.Verb = "comand" }), []string{"invalid", "step 2"}},
	} {
		_, err := host.Step(ctx, spec.StepInput{Node: c.node, Step: []spec.Step{aRun("touch " + file), c.last}})
		for _, says := range c.says {
			if err == nil || !strings.Contains(err.Error(), says) {
				t.Errorf("%s: %v, want %q in it", name, err, says)
			}
		}
	}
	for _, name := range []string{"CHARLY_BIN", "CHARLY_VERSION"} {
		in := spec.StepInput{Node: "guide", Step: []spec.Step{aRun("touch " + file)}, Env: map[string]spec.Text{name: "x"}}
		if _, err := host.Step(ctx, in); err == nil || !strings.Contains(err.Error(), "invalid") || !strings.Contains(err.Error(), name) {
			t.Errorf("the variable %s of a request: %v", name, err)
		}
	}
	asked := spec.StepInput{Node: "guide", Step: []spec.Step{aRun("touch " + file)}}
	if _, err := host.Step(inCall(madeUpCall), asked); err == nil || !strings.Contains(err.Error(), "is not a core-issued call") {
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
	if _, err := hostStepRow(by, []byte(`{"node":"guide","step":{}}`), fmt.Appendf(nil, `{"call_id":%q}`, askerCall)); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("a request of another form: %v", err)
	}
}

// TestTheStepsOfALocalNodeRun (D-ROLE-9): the nodes of a call are those of its project, then those of the local document.
func TestTheStepsOfALocalNodeRun(t *testing.T) {
	file := documentHost(t, "mine: {doc: {}}\n")
	running(t, hostPlugin(t, "kind:doc").Key, pickyKind{}, "kind:doc", "validate", "resolve")
	host, ctx := stepping(t)
	asked := spec.StepInput{Node: "mine", Step: []spec.Step{aCheck("true")}}
	if out, err := host.Step(ctx, asked); err != nil || outcomes(out) != "passed" {
		t.Errorf("%+v, %v", out.Result, err)
	}
	if err := os.WriteFile(file, []byte("mine: {doc: {desc: d}}\n"), 0o600); err != nil {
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
			out, err := host.Step(ctx, spec.StepInput{Node: "guide", Env: map[string]spec.Text{"LANE_ITEM": spec.Text(want)}, Step: []spec.Step{aCheck(`printf %s "$LANE_ITEM"`)}})
			if err != nil || outcomes(out) != "passed" || printed(out.Result[0]) != want {
				t.Errorf("%s: %+v, %v", want, out.Result, err)
			}
		})
	}
	lanes.Wait()
}

// TestACheckRunsItsCommandsInItsVenue (D-VENUE-5): core holds the venue a check observes, and that of no other
// node.
func TestACheckRunsItsCommandsInItsVenue(t *testing.T) {
	servedProject(t)
	look := servingPlugin{Key: "look@v1", Provide: []spec.Key{"verb:look"}}
	ctx, header := asking(t, look, "verb:look", "web")
	call := hostCoreCall{Key: "verb:look", Identity: "web",
		Context: inVenue(inTheProject(t), "web", specexec.ShellExecutor{MachineVenue: true})}
	recordCoreCall(t.Name()+"/look@v1/verb:look", call)
	for _, identity := range []spec.Ref{"", "web"} {
		if _, venue, err := hostVenue(ctx, identity, header); err != nil || venue != nil && venue.Kind() != "host" {
			t.Errorf("%q: %v, %v", identity, venue, err)
		}
	}
	if call.heldVenue("web") == nil || call.heldVenue("app") != nil {
		t.Error("the venue of web is the one of another node, or of none")
	}
}

// inDeployment is stepping, with a driver that gives venue as the one of the deployment `app` and serves these methods.
func inDeployment(t *testing.T, venue string, methods ...spec.Word) (*sdk.Executor, context.Context, *[]spec.CheckInput) {
	t.Helper()
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	builtinPlugins = append(schemaBuiltins(), podman)
	running(t, pluginKey(podman.Repo, "b0"), overSocket(t, &terminalDriver{venue: venue}), "driver:podman", methods...)
	told := new([]spec.CheckInput)
	host, ctx := steppingWith(t, func(verb pb.CharlyServer) pb.CharlyServer { return toldVerb{verb, told} })
	return host, ctx, told
}

// otherMachine puts a podman in front of PATH that runs what it is told to run in a container, as a machine that has
// these programs. It returns the file that has the container of each command.
func otherMachine(t *testing.T, programs map[string]string) string {
	t.Helper()
	bin, asked := t.TempDir(), filepath.Join(t.TempDir(), "asked")
	programs["podman"] = "[ \"$1\" != inspect ] || exit 1\nwhile :; do case \"$1\" in box|den) break;; sh|bash) exec \"$@\";; esac; shift; done\necho \"$1\" >> " + asked +
		"\nshift\nexport HOME=/home/guest PATH=" + bin + "/in:$PATH\nexec \"$@\""
	for name, body := range programs {
		at := filepath.Join(bin, "in", name)
		if name == "podman" {
			at = filepath.Join(bin, name)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, []byte("#!/bin/sh\n"+body+"\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return asked
}

const boxVenue = `{"container":{"driver":"podman","name":"box"},"access":["exec","copy"]}`

// TestTheStepsOfADeploymentRunInItsVenue (D-PROTO-15, D-SCH-14): core takes the venue from the driver, tells it the verb,
// and gives a step the names of the user and the processor there.
func TestTheStepsOfADeploymentRunInItsVenue(t *testing.T) {
	asked := otherMachine(t, map[string]string{
		"id": `case "$1" in -un) echo guest;; -u) echo 7;; -g) echo 8;; esac`, "uname": "echo aarch64"})
	host, ctx, told := inDeployment(t, boxVenue, "venue")
	out, err := host.Step(ctx, spec.StepInput{Node: "app", Step: []spec.Step{
		aCheck("echo ${HOME} ${USER} ${UID} ${GID} ${ARCH} ${BUILD_ARCH}"), aCheck("exit 3")}})
	if err != nil || outcomes(out) != "passed failed" {
		t.Fatalf("%v, %+v", err, out)
	}
	if got := printed(out.Result[0]); got != "/home/guest guest 7 8 arm64 aarch64\n" {
		t.Errorf("the names of the venue: %q", got)
	}
	if ran, err := os.ReadFile(asked); err != nil || strings.Count(string(ran), "box\n") < 3 {
		t.Errorf("%q, %v: want the question and both steps in the container", ran, err)
	}
	want := spec.VenueOutput{"container": map[string]any{"driver": "podman", "name": "box", "namespace": "default"}, "access": []any{"exec", "copy"}}
	for _, in := range *told {
		if !reflect.DeepEqual(in.Venue, want) || in.Phase != "deployment" {
			t.Errorf("the verb is told %+v", in)
		}
	}
}

// TestAStepOfAnInnerDeploymentRunsThroughTheOuterOne: a venue that the driver gives `via` another is reached from there,
// for the question what it is and for each step (D-VENUE-5).
func TestAStepOfAnInnerDeploymentRunsThroughTheOuterOne(t *testing.T) {
	asked := otherMachine(t, map[string]string{"id": "echo 7", "uname": "echo aarch64"})
	host, ctx, _ := inDeployment(t, `{"container":{"driver":"podman","name":"den"},"access":["exec"],"via":`+boxVenue+`}`, "venue")
	out, err := host.Step(ctx, spec.StepInput{Node: "app.inner", Step: []spec.Step{aCheck("echo ${ARCH}")}})
	if err != nil || outcomes(out) != "passed" || printed(out.Result[0]) != "arm64\n" {
		t.Fatalf("%v, %+v", err, out)
	}
	if ran, err := os.ReadFile(asked); err != nil || string(ran) != "box\nden\nbox\nden\n" {
		t.Errorf("%q, %v: want both commands in the outer container first, then in the inner one", ran, err)
	}
}

// TestAStepOfADeploymentIsRefused where its venue cannot run it, or does not say what a step asks for.
func TestAStepOfADeploymentIsRefused(t *testing.T) {
	gone := map[string]string{"id": "echo 7", "uname": "echo aarch64", "sh": "echo it is gone >&2; exit 125", "bash": "echo it is gone >&2; exit 125"}
	nameless := map[string]string{"id": `echo 7; [ "$1" != -un ]`, "uname": "echo sparc"}
	for name, c := range map[string]struct {
		machine map[string]string
		venue   string
		methods []spec.Word
		text    string
		env     map[string]spec.Text
		says    []string
	}{
		"a driver without a venue":         {nil, boxVenue, []spec.Word{"status"}, "true", nil, []string{"unmet", "serves no venue"}},
		"a venue without exec":             {nil, `{"container":{"driver":"podman","name":"box"},"access":["copy"]}`, []spec.Word{"venue"}, "true", nil, []string{"invalid", "container does not serve exec"}},
		"a venue core runs nothing in":     {nil, `{"script":{},"access":["exec","copy"]}`, []spec.Word{"venue"}, "true", nil, []string{"unmet", "script"}},
		"a venue that is gone":             {gone, boxVenue, []spec.Word{"venue"}, "true", nil, []string{"unavailable", "the deployment app", "it is gone"}},
		"a venue whose shell fails":        {map[string]string{"sh": "echo no room >&2; exit 2", "bash": "echo no room >&2; exit 2"}, boxVenue, []spec.Word{"venue"}, "true", nil, []string{"unavailable", "exit 2, no room"}},
		"variables of a stage":             {nil, boxVenue, []spec.Word{"venue"}, "true", map[string]spec.Text{"LANE": "a"}, []string{"invalid", "the deployment app"}},
		"a user without a name":            {nameless, boxVenue, []spec.Word{"venue"}, "${USER}", nil, []string{"invalid", "nothing gives ${USER}"}},
		"a user with an empty name":        {map[string]string{"id": "true", "uname": "echo sparc"}, boxVenue, []spec.Word{"venue"}, "${USER}", nil, []string{"invalid", "nothing gives ${USER}"}},
		"a processor charly does not name": {nameless, boxVenue, []spec.Word{"venue"}, "${ARCH}", nil, []string{"invalid", "nothing gives ${ARCH}"}},
		"the binary of charly":             {nameless, boxVenue, []spec.Word{"venue"}, "${CHARLY_BIN}", nil, []string{"invalid", "nothing gives ${CHARLY_BIN}"}},
		"the binary, as a shell names it":  {nameless, boxVenue, []spec.Word{"venue"}, "command $CHARLY_BIN version", nil, []string{"invalid", "nothing gives ${CHARLY_BIN}"}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.machine != nil {
				otherMachine(t, c.machine)
			}
			host, ctx, told := inDeployment(t, c.venue, c.methods...)
			step := spec.Step{Check: "c", Verb: "kernel.kernel_param", Input: map[string]any{"name": c.text}}
			if script, ok := strings.CutPrefix(c.text, "command "); ok {
				step = aCheck(script)
			}
			here := aCheck("true")
			here.On = &spec.CheckOn{Host: &struct{}{}}
			_, err := host.Step(ctx, spec.StepInput{Node: "app", Env: c.env, Step: []spec.Step{here, step}})
			for _, says := range c.says {
				if err == nil || !strings.Contains(err.Error(), says) {
					t.Errorf("%v, want %q in it", err, says)
				}
			}
			if len(*told) > 0 {
				t.Error("a step ran")
			}
		})
	}
}

// TestAVerbWhosePluginDoesNotStartFailsItsStep: the verdict says why.
func TestAVerbWhosePluginDoesNotStartFailsItsStep(t *testing.T) {
	host, ctx := stepping(t)
	absent := spec.Step{Check: "c", Verb: "kernel.kernel_param", Input: map[string]any{"name": "a"}}
	out, err := host.Step(ctx, spec.StepInput{Node: "guide", Step: []spec.Step{absent}})
	if err != nil || outcomes(out) != "failed" || !strings.Contains(string(out.Result[0].Message), "no such plugin") {
		t.Errorf("%v, %+v", err, out)
	}
}

// TestAVerbIsSentOnlyACheckInputThatCoreAccepts (D-PROTO-6): what core builds is held to #CheckInput before a verb
// gets it, so a venue with none of the fields of one is told to no verb.
func TestAVerbIsSentOnlyACheckInputThatCoreAccepts(t *testing.T) {
	stepping(t)
	load, err := theProject.valid("step")
	if err != nil {
		t.Fatal(err)
	}
	verbs := &stepVerbs{project: load, node: load.named["guide"], venue: &stepVenue{output: spec.VenueOutput{}}}
	step := aCheck("true")
	step.Verb, step.Input, step.Phase = "command", "true", "deployment"
	if _, err := verbs.observe(t.Context(), &step); err == nil || !strings.Contains(err.Error(), "invalid: verb command: #CheckInput") {
		t.Errorf("a venue that names no access: %v", err)
	}
}
