package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"runtime"
	"strings"
	"syscall"

	"cuelang.org/go/cue"
	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/callerror"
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
	var in spec.StepInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, callerror.Errorf("invalid", "step: %s", err)
	}
	if err := call.permit("step", spec.MethodPermits["step"], in.Node); err != nil {
		return nil, err
	}
	project, err := projectOf(call.Context).valid("step")
	if err != nil {
		return nil, err
	}
	node := project.named[in.Node]
	if err := call.runsStepsOf(node, in.Node); err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	venue, err := machineVenue(in.Env)
	if err != nil {
		return nil, err
	}
	steps, err := project.authoredSteps(node, in.Step, venue.variables)
	if err != nil {
		return nil, err
	}
	verbs := &stepVerbs{project: project, node: node, identity: in.Node, venue: venue}
	runner := stepRunner{stepkit.NewRunner(stepkit.RunnerConfig{Exec: venue.executor, Verbs: verbs}), venue.variables}
	out := spec.StepOutput{Result: make([]spec.StepVerdict, len(steps))}
	for i, step := range steps {
		verdict := spec.StepVerdict{Outcome: "skipped"}
		if err := ctx.Err(); err != nil {
			verdict.Message = spec.Text("not run: " + err.Error())
		} else {
			verbs.observed, verbs.failed = nil, nil
			verdict = runner.run(ctx, step)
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

// runsStepsOf refuses a request about a node whose steps core cannot run. A node that is no deployment has no venue of
// its own, and only the plugin that serves its kind knows that its steps run on the host, as those of a stage do.
func (c hostCoreCall) runsStepsOf(node *linkedNode, identity spec.Ref) error {
	switch {
	case node == nil:
		return callerror.Errorf("denied", "step: %q is no node of the project of the call (D-ROLE-7)", identity)
	case node.deployment():
		return callerror.Errorf("unavailable", "step: core cannot reach the venue of the deployment %s", identity)
	case node.Plugin.Key != c.Caller:
		return callerror.Errorf("unavailable", "step: core does not know the venue of the steps of %s: it is a %s, and another plugin serves that kind", identity, node.word())
	}
	return nil
}

// authoredSteps are the steps of a node, each judged and its defaults filled in by the schema of the node's project. A
// step core cannot run, and one with a name that nothing gives a value, is refused here, before the first one runs.
func (p *loadedProject) authoredSteps(node *linkedNode, written []spec.Step, variables map[string]string) ([]*spec.Step, error) {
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
		case step.On != nil && step.On.Node != "":
			what = "a check on another node"
		}
		if what != "" {
			return nil, callerror.Errorf("unavailable", "step %d of %s: core cannot run %s for a plugin", i+1, node.Identity, what)
		}
		if unknown := namesNothingGives(*step, variables); len(unknown) > 0 {
			return nil, callerror.Errorf("invalid", "step %d of %s: nothing gives ${%s} a value here", i+1, node.Identity, strings.Join(unknown, "}, ${"))
		}
		steps[i] = step
	}
	return steps, nil
}

// namesNothingGives are the names of a step that charly does not supply, outside the text of a command. That one a
// shell reads, which has the variables of the request and its own.
func namesNothingGives(step spec.Step, variables map[string]string) []string {
	if stepkit.VerbOf(&step) == "command" {
		step.Command, step.Input = "", nil
	}
	return stepkit.ExpandOpVars(&step, variables)
}

// filled judges value by a definition of the schema of the node's project, and decodes it with its defaults into out.
func (p *loadedProject) filled(node *linkedNode, definition string, value, out any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	table := node.Project.kinds
	shaped := table.schema.LookupPath(cue.ParsePath(definition)).Unify(table.ctx.CompileBytes(data))
	if data, err = shaped.MarshalJSON(); err != nil { // it refuses a value the definition refuses, or one that is not complete
		return err
	}
	return json.Unmarshal(data, out)
}

// stepVenue is where the steps of a request run: what a verb is told of it, how core runs a command there, and what
// charly substitutes in a step (D-SCH-7).
type stepVenue struct {
	output    spec.VenueOutput
	executor  spec.DeployExecutor
	os        []spec.Name
	variables map[string]string
}

// machineVenue is the host's own venue, whose commands have the variables of env, and those core gives every step. A
// request that gives the binary or the version of charly is refused: they say which charly runs the step.
func machineVenue(env map[string]spec.Text) (*stepVenue, error) {
	binary, err := activeCharlyBinary()
	if err != nil {
		return nil, err
	}
	system, err := hostenv.DetectHostDistro()
	if err != nil {
		return nil, err
	}
	me, err := user.Current()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var kernel syscall.Utsname
	if err := syscall.Uname(&kernel); err != nil {
		return nil, err
	}
	var machine []byte
	for _, c := range kernel.Machine {
		if c != 0 {
			machine = append(machine, byte(c))
		}
	}
	commands := map[string]string{"CHARLY_BIN": binary, "CHARLY_VERSION": CharlyVersion()}
	variables := map[string]string{"HOME": home, "USER": me.Username, "UID": me.Uid, "GID": me.Gid,
		"ARCH": runtime.GOARCH, "BUILD_ARCH": string(machine)}
	for name, value := range env {
		if commands[name] != "" {
			return nil, callerror.Errorf("invalid", "#StepInput.env: %s is a name whose value charly gives every step", name)
		}
		commands[name] = string(value)
	}
	venue := &stepVenue{
		output:   spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec", "copy", "log", "forward"}},
		executor: specexec.ShellExecutor{MachineVenue: true, Env: commands}, variables: variables,
	}
	for _, word := range append([]string{system.ID}, system.IDLike...) {
		venue.os = append(venue.os, spec.Name(word))
	}
	return venue, nil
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
	serving, err := v.project.servingIn(v.node.Project, spec.WordUse{Class: string(ClassVerb), Word: spec.Word(step.Verb)})
	if err != nil {
		return out, err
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

// servingIn is the plugin that serves a word where the documents of a project write it (D-PLUG-8).
func (p *loadedProject) servingIn(project *project, word spec.WordUse) (servingPlugin, error) {
	for _, scope := range p.Scopes {
		if scope.Project == project {
			serving, err := resolveWord(scope.Words, p.builtins(), wordKey(word))
			if err != nil {
				return serving, fmt.Errorf("%s %s %w", word.Class, word.Word, err)
			}
			return serving, nil
		}
	}
	return servingPlugin{}, fmt.Errorf("%s %s: the project %s is not in the load", word.Class, word.Word, project.Key)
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
	if venue, _ := c.authority().Context.Value(callVenueKey{}).(callVenue); venue.identity == identity {
		return venue.executor
	}
	return nil
}
