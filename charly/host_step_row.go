package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// hostStepRow answers the `step` row (D-PROTO-15): core runs the steps a command sends against a node of the call,
// and returns one verdict for each. The request names the node, the steps and the variables of a stage. The venue, the
// phase, the operating system and each #CheckInput are core's.
func hostStepRow(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
	call, err := servedCall(ctx, "step", headerJSON)
	if err != nil {
		return nil, err
	}
	var in stepRequest
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, callerror.Errorf("invalid", "step: %s", err)
	}
	call.found = &foundNode{}
	node, err := call.askedNode("step", in.Node)
	if err != nil {
		return nil, err
	}
	project := call.found.load
	switch node.kind() {
	case defaultKind, "box", "source":
		return nil, callerror.Errorf("invalid", "step: %s is a %s, whose checks run in its check instances: name the instance or a deployment (D-CHK-3)", in.Node, node.kind())
	}
	steps, err := project.authoredSteps(node, in.Step)
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	out := spec.StepOutput{Result: make([]spec.StepVerdict, len(steps))}
	venues, err := call.venuesOfSteps(ctx, project, node, in, steps)
	if err == nil {
		err = eachNameIsGiven(node, steps, venues)
	}
	if err != nil && ctx.Err() == nil { // at the end of the call the answer names the steps that did not run
		return nil, err
	}
	for i := range out.Result {
		verdict := spec.StepVerdict{Outcome: "skipped"}
		if err := ctx.Err(); err != nil {
			verdict.Message = spec.Text("not run: " + err.Error())
		} else {
			venue := venues[i]
			verbs := &stepVerbs{project: project, node: node, identity: in.Node, venue: venue}
			runner := stepRunner{stepkit.NewRunner(stepkit.RunnerConfig{Exec: venue.executor, Verbs: verbs}), venue.variables}
			verdict = runner.run(ctx, steps[i])
			verdict.Observed = verbs.observed
			if verbs.failed != nil {
				verdict.Error = errorOf(verbs.failed)
			}
		}
		verdict.Step = spec.Count(i + 1)
		out.Result[i] = verdict
	}
	return json.Marshal(out)
}

// stepRequest is a #StepInput with its steps as they were sent: decoded, a step has lost a field it does not have.
type stepRequest struct {
	Node spec.Ref             `json:"node"`
	Step []json.RawMessage    `json:"step"`
	Env  map[string]spec.Text `json:"env"`
}

// authoredSteps are the steps of a node, each judged and its defaults filled in by the schema of the node's project
// (D-PROTO-6). A step core cannot run is refused here, before the first one runs.
func (p *loadedProject) authoredSteps(node *linkedNode, written []json.RawMessage) ([]*spec.Step, error) {
	steps := make([]*spec.Step, len(written))
	for i := range written {
		step := new(spec.Step)
		if err := p.filled(node, "#DeploymentStep", written[i], step); err != nil {
			return nil, callerror.Errorf("invalid", "step %d of %s: %s", i+1, node.Identity, err)
		}
		what := ""
		switch {
		case step.IsHarness():
			what = "a harness step"
		case step.Render != nil:
			what = "a `render:`"
		}
		if what != "" {
			return nil, callerror.Errorf("unavailable", "step %d of %s: core cannot run %s for a plugin", i+1, node.Identity, what)
		}
		steps[i] = step
	}
	return steps, nil
}

// eachNameIsGiven refuses a step with a name that nothing gives a value where the step runs.
func eachNameIsGiven(node *linkedNode, steps []*spec.Step, venues []*stepVenue) error {
	for i, step := range steps {
		if unknown := venues[i].namesNothingGives(*step); len(unknown) > 0 {
			return callerror.Errorf("invalid", "step %d of %s: nothing gives ${%s} a value here", i+1, node.Identity, strings.Join(unknown, "}, ${"))
		}
	}
	return nil
}

// namesNothingGives are the names of a step that nothing gives a value in the venue. The text of a command is read by a
// shell, which has the variables of the venue and its own. So there it is only a name charly supplies (D-SCH-14, §17.3)
// that the venue has no value for: the shell would read it as empty, or as something else of that name.
func (v *stepVenue) namesNothingGives(step spec.Step) []string {
	var unknown []string
	if stepkit.VerbOf(&step) == "command" {
		text := spec.Step{Command: step.Command, Input: step.Input}
		for _, name := range stepkit.ExpandOpVars(&text, v.variables) {
			if _, given := v.commands[name]; !given && slices.Contains(suppliedNames, name) {
				unknown = append(unknown, name)
			}
		}
		for _, name := range charlyVariable.FindAllStringSubmatch(fmt.Sprint(step.Command, step.Input), -1) {
			if _, given := v.commands[name[1]]; !given {
				unknown = append(unknown, name[1])
			}
		}
		step.Command, step.Input = "", nil
	}
	return append(unknown, stepkit.ExpandOpVars(&step, v.variables)...)
}

// suppliedNames are the names whose value charly gives a step.
var suppliedNames = []string{"HOME", "USER", "UID", "GID", "ARCH", "BUILD_ARCH", "CHARLY_BIN", "CHARLY_VERSION"}

// charlyVariable is a variable of a shell that only charly gives.
var charlyVariable = regexp.MustCompile(`\$(CHARLY_BIN|CHARLY_VERSION)\b`)

// filled judges value by a definition of the schema of the node's project, and decodes it with its defaults into out.
func (p *loadedProject) filled(node *linkedNode, definition string, value, out any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	table := node.Project.kinds
	return climodel.ReceiveJSON(table.ctx, table.schema, definition, data, out)
}

// stepVenue is where steps run: what a verb is told of it, how core runs a command there, what charly substitutes in a
// step (D-SCH-14), and the variables that core gives each command.
type stepVenue struct {
	output    spec.VenueOutput
	executor  spec.DeployExecutor
	os        []spec.Name
	variables map[string]string
	commands  map[string]string
	endpoint  map[string]spec.ResolvedEndpoint // those of the stack of the steps, as they are reached here (D-CAP-8)
}

// venuesOfSteps is where each step of a request runs (D-VERB-3): one of a deployment in the venue its driver gives, one of
// any other node on the host, and a check with `on:` on the host or in the venue of the node it names. A venue is asked
// once, and only when a step runs there.
func (c hostCoreCall) venuesOfSteps(ctx context.Context, project *loadedProject, node *linkedNode, in stepRequest, steps []*spec.Step) ([]*stepVenue, error) {
	out, known := make([]*stepVenue, len(steps)), map[spec.Ref]*stepVenue{}
	for i, step := range steps {
		var at spec.Ref // none is the host
		if step.On != nil {
			at = step.On.Node
		} else if node.deployment() {
			at = in.Node
		}
		if known[at] == nil {
			venue, err := c.stepVenueAt(ctx, project, node, in, at)
			if err != nil {
				return nil, err
			}
			known[at] = venue
		}
		out[i] = known[at]
	}
	return out, nil
}

// stepVenueAt is the venue of the deployment `at`, or the host where that is empty, for steps of the node of a request.
func (c hostCoreCall) stepVenueAt(ctx context.Context, project *loadedProject, node *linkedNode, in stepRequest, at spec.Ref) (venue *stepVenue, err error) {
	if at == "" {
		return machineVenue(ctx, in.Env) // core publishes no port, so no endpoint of a stack is reached there
	}
	if _, err := c.askedNode("step", at); err != nil {
		return nil, err
	}
	if venue, err = c.venueOfDeployment(ctx, at, in.Env); err == nil && at == in.Node {
		venue.endpoint, err = project.endpointsInItsVenue(node)
	}
	return venue, err
}

// endpointsInItsVenue are the endpoints the stack of a deployment provides, as they are reached in its venue (D-VERB-9,
// D-CAP-8): each at its own port, on the loopback where it names no host. #CheckInput fills in their defaults.
func (p *loadedProject) endpointsInItsVenue(n *linkedNode) (map[string]spec.ResolvedEndpoint, error) {
	out := map[string]spec.ResolvedEndpoint{}
	for _, provided := range endpointsOf(p.stacks[n]) {
		var endpoint spec.ResolvedEndpoint
		if err := provided.body.Decode(&endpoint); err != nil {
			return nil, fmt.Errorf("%s: %w", provided.at(), err)
		}
		if endpoint.Host == "" {
			endpoint.Host = "localhost"
		}
		out[provided.name.Value] = endpoint
	}
	return out, nil
}

// venueOfDeployment is the venue that the driver of a deployment gives, reached through those of the deployments around
// it (D-NEST-5), and observed. A command there cannot be given the
// variables of a stage.
func (c hostCoreCall) venueOfDeployment(ctx context.Context, identity spec.Ref, env map[string]spec.Text) (*stepVenue, error) {
	if len(env) > 0 {
		return nil, callerror.Errorf("invalid", "#StepInput.env: a step runs in the deployment %s, and only a step on the host has the variables of a stage", identity)
	}
	if err := reachable(c, "step", identity); err != nil {
		return nil, err
	}
	output, err := c.venueAt(ctx, c.found.load, c.found.n, opExec)
	if err != nil {
		return nil, err
	}
	executor, err := specexec.VenueFromOutput(output)
	if err != nil {
		return nil, callerror.Errorf("unmet", "step of %q: %s", identity, err)
	}
	venue := &stepVenue{output: output, executor: executor}
	if err := venue.observe(ctx); err != nil {
		return nil, callerror.Errorf("unavailable", "step: the venue of the deployment %s: %s", identity, err)
	}
	return venue, nil
}

// machineVenue is the host's own venue, whose commands have the variables of env, and those core gives every step. A
// request that gives the binary or the version of charly is refused: they say which charly runs the step.
func machineVenue(ctx context.Context, env map[string]spec.Text) (*stepVenue, error) {
	binary, err := activeCharlyBinary()
	if err != nil {
		return nil, err
	}
	commands := map[string]string{"CHARLY_BIN": binary, "CHARLY_VERSION": CharlyVersion()}
	for name, value := range env {
		if commands[name] != "" {
			return nil, callerror.Errorf("invalid", "#StepInput.env: %s is a name whose value charly gives every step", name)
		}
		commands[name] = string(value)
	}
	venue := &stepVenue{
		output:   spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec", "copy", "log", "forward"}},
		executor: specexec.ShellExecutor{MachineVenue: true}, // without commands, which say nothing of the host
		commands: commands,
	}
	if err := venue.observe(ctx); err != nil {
		return nil, callerror.Errorf("unavailable", "step: the host: %s", err)
	}
	venue.executor = specexec.ShellExecutor{MachineVenue: true, Env: commands}
	return venue, nil
}

// venueFacts prints, after a line of its own, the names of the user and the processor of a venue that the venue has a
// value for, and then the file that says what its system is, where there is one (os-release(5)).
const venueFacts = `printf '\n%s\n' ` + venueAnswers + `
say() { [ -z "$2" ] || printf '%s=%s\n' "$1" "$2"; }
say HOME "$HOME"
name=$(id -un) && say USER "$name"
number=$(id -u) && say UID "$number"
group=$(id -g) && say GID "$group"
machine=$(uname -m) && say BUILD_ARCH "$machine"
echo ` + venueSystem + `
for file in /etc/os-release /usr/lib/os-release; do
	if [ -e "$file" ]; then cat "$file" || exit; break; fi
done`

// venueAnswers opens what venueFacts prints of a venue, because the profile of a machine may print something before
// it. venueSystem opens the file about its system.
const venueAnswers, venueSystem = "charly:venue", "charly:system"

// processors are the names charly has for what `uname -m` prints (D-SCH-14).
var processors = map[string]string{"x86_64": "amd64", "aarch64": "arm64", "armv6l": "arm", "armv7l": "arm"}

// observe asks the venue for what charly substitutes in a step (D-SCH-14) and for its system. A name the venue has no
// value for is left out, so a step with it is refused. A system that does not say what it is has no words, and
// #CheckInput has `os` optional for it.
func (v *stepVenue) observe(ctx context.Context) error {
	stdout, stderr, exit, err := v.executor.RunCapture(ctx, venueFacts)
	if err != nil {
		return err
	}
	_, answers, _ := strings.Cut(stdout, "\n"+venueAnswers+"\n")
	names, system, complete := strings.Cut(answers, venueSystem+"\n")
	if exit != 0 || !complete {
		return fmt.Errorf("it does not say what it is: exit %d, %s", exit, strings.TrimSpace(stderr))
	}
	v.variables = map[string]string{}
	for line := range strings.Lines(names) {
		name, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		v.variables[name] = value
	}
	if arch := processors[v.variables["BUILD_ARCH"]]; arch != "" {
		v.variables["ARCH"] = arch
	}
	said := map[string]string{}
	for line := range strings.Lines(system) {
		key, value, _ := hostenv.SplitOsReleaseLine(line)
		said[key] = value
	}
	for word := range strings.FieldsSeq(said["ID"] + " " + said["ID_LIKE"]) {
		var name spec.Name // a word that is none, such as `sles_sap`, can be no key of a `package_map`
		if climodel.DecodeReceivedJSON("#Name", []byte(strconv.Quote(word)), &name) == nil {
			v.os = append(v.os, name)
		}
	}
	return nil
}

// stepRunner is the walk every runner of steps shares, with the variables of the venue. The command of a step is shell
// text, so a name in it that is not one of them is left to the shell.
type stepRunner struct {
	*stepkit.Runner
	variables map[string]string
}

func (r stepRunner) run(ctx context.Context, step *spec.Step) spec.StepVerdict {
	found := stepkit.RunOne(ctx, r.forStep(step), step)
	verdict := spec.StepVerdict{Outcome: "failed", Message: spec.Text(found.Message)}
	switch found.Status {
	case spec.StatusPass:
		verdict = spec.StepVerdict{Outcome: "passed"}
	case spec.StatusSkip:
		verdict.Outcome = "skipped"
	}
	return verdict
}

// forStep is the runner for one step: every name the step mentions and charly does not supply stands for itself.
func (r stepRunner) forStep(step *spec.Step) stepRunner {
	read := *step
	variables := maps.Clone(r.variables)
	for _, name := range stepkit.ExpandOpVars(&read, r.variables) {
		variables[name] = "${" + name + "}"
	}
	return stepRunner{r.Runner, variables}
}

// EffectiveEnv is what the walk substitutes in a step.
func (r stepRunner) EffectiveEnv() map[string]string { return r.variables }

// stepVerbs calls the verb of a check on the plugin that serves it where the node is written (D-PLUG-8).
type stepVerbs struct {
	project  *loadedProject
	node     *linkedNode
	identity spec.Ref
	venue    *stepVenue
	observed *spec.CheckOutput // by the last call, when it ended in a result
	failed   error             // what the last call ended with instead of one
}

// errorOf is err as the #Error of a verdict: the one a plugin answered with, or one with the code err stands for.
func errorOf(err error) *spec.Error {
	var said *callerror.Error
	errors.As(callerror.Received(callerror.Answer(err), nil), &said)
	return &said.Said
}

// RunVerb has the plugin of the step's verb observe once. The verb runs in the venue of the step, and so does every
// command it asks core for (D-VENUE-5).
func (v *stepVerbs) RunVerb(ctx context.Context, step *spec.Step) (out spec.CheckOutput, known bool, err error) {
	v.observed = nil // what an earlier try saw is not what this one ended with
	if out, err = v.observe(ctx, step); err == nil {
		v.observed = &out
	}
	v.failed = err
	return out, true, err
}

func (v *stepVerbs) observe(ctx context.Context, step *spec.Step) (out spec.CheckOutput, err error) {
	serving, err := v.project.servingIn(v.node.Project, spec.Key("verb:"+step.Verb))
	if err != nil {
		return out, fmt.Errorf("verb %s %w", step.Verb, err)
	}
	prov, err := providerIn(ctx, serving, ClassVerb, step.Verb)
	if err != nil {
		return out, err
	}
	written := spec.Opaque{
		"config": spec.Opaque{step.Verb[strings.LastIndexByte(step.Verb, '.')+1:]: step.Input}, // D-VERB-9
		"venue":  v.venue.output, "os": v.venue.os,
		"phase": step.Phase, // #DeploymentStep gives it, for the steps of a stage are deployment checks (D-FLOW-1)
	}
	if step.RunAs != "" {
		written["run_as"] = step.RunAs
	}
	if len(v.venue.endpoint) > 0 {
		written["endpoint"] = v.venue.endpoint
	}
	var in spec.CheckInput
	if err := v.project.filled(v.node, "#CheckInput", written, &in); err != nil {
		return out, callerror.Errorf("invalid", "verb %s: %s", step.Verb, err)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	reply, err := callProvider(inVenue(ctx, v.identity, v.venue.executor), prov, opCheck, v.identity, payload)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(reply, &out)
	return out, err
}

// callVenueKey is the key of the venue a call runs in, in the context of the call.
type callVenueKey struct{}

type callVenue struct {
	identity spec.Ref
	executor spec.DeployExecutor
}

// inVenue is the context of a call about identity, whose venue core reaches with executor.
func inVenue(ctx context.Context, identity spec.Ref, executor spec.DeployExecutor) context.Context {
	return context.WithValue(ctx, callVenueKey{}, callVenue{identity, executor})
}

// heldVenue is the venue core made the call in, when that is the one of identity.
func (c hostCoreCall) heldVenue(identity spec.Ref) spec.DeployExecutor {
	if venue, _ := c.Context.Value(callVenueKey{}).(callVenue); venue.identity == identity {
		return venue.executor
	}
	return nil
}
