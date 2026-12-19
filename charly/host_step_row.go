package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// host_step_row.go — the `step` host row (DESIGN §4.6, D-PROTO-15): core runs the authored steps a
// subcommand sends against a node of the call's project. The request names the node and the
// steps; core resolves the node's venue, builds each #CheckInput, calls the verb owners and
// applies each step's modifiers and matchers once (D-ROLE-5) through the stepkit walk.

// hostStepRow answers one `step` request with one #StepVerdict per requested step, in order.
func hostStepRow(ctx context.Context, payload, headerJSON []byte) ([]byte, error) {
	in, err := decodeStepInput(payload)
	if err != nil {
		return nil, err
	}
	caller, err := authorizeStepRow(ctx, in, headerJSON)
	if err != nil {
		return nil, err
	}
	ex, err := hostVenues().Resolve(string(in.Node), func(owner string) bool { return hostCallerProvides(caller, owner) })
	if err != nil {
		return nil, fmt.Errorf("unavailable: step: %w", err)
	}
	carrier := &hostCheckCarrier{execFn: func() spec.DeployExecutor { return ex }, mode: spec.CheckModeLive}
	runner := stepkit.NewRunner(stepkit.RunnerConfig{
		Exec:  ex,
		Mode:  spec.CheckModeLive,
		Verbs: &hostVerbResolver{cc: carrier},
	})
	verdicts := make([]spec.StepVerdict, 0, len(in.Step))
	for i := range in.Step {
		step := &in.Step[i]
		if err := ctx.Err(); err != nil {
			verdicts = append(verdicts, spec.StepVerdict{Step: spec.Count(i + 1), Outcome: "skipped", Message: spec.Text("not run: " + err.Error())})
			continue
		}
		verdicts = append(verdicts, stepVerdict(i+1, stepkit.RunOne(ctx, runner, step)))
	}
	return json.Marshal(spec.StepOutput{Result: verdicts})
}

// decodeStepInput decodes #StepInput and refuses a field it does not define, naming the field
// (D-PROTO-6 `invalid`): a plugin never supplies a venue, a phase, an operating system, an
// endpoint or a #CheckInput (D-PROTO-15).
func decodeStepInput(payload []byte) (spec.StepInput, error) {
	var in spec.StepInput
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, fmt.Errorf("invalid: step: decode #StepInput: %w", err)
	}
	if strings.TrimSpace(string(in.Node)) == "" {
		return in, fmt.Errorf("invalid: step: #StepInput.node is empty")
	}
	return in, nil
}

// authorizeStepRow applies the permission rule of D-PROTO-12 to a `step` request: the call being
// served is the run of a subcommand the caller serves, and the node is in the call's project.
// It runs before any step does and answers `denied`.
func authorizeStepRow(ctx context.Context, in spec.StepInput, headerJSON []byte) (string, error) {
	var h struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return "", fmt.Errorf("denied: step: decode call header: %w", err)
	}
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok || rec.Project == "" {
		return "", fmt.Errorf("denied: step: call %q is not a core-issued call with a project (D-PROTO-12)", h.CallID)
	}
	if !strings.HasPrefix(rec.Key, string(ClassCommand)+":") {
		return "", fmt.Errorf("denied: step: call %q serves %s, not the run of a subcommand (D-PROTO-15)", h.CallID, rec.Key)
	}
	caller := hostCallerFrom(ctx)
	if caller == "" || !hostCallerProvides(caller, rec.Key) {
		return "", fmt.Errorf("denied: step: caller %q does not serve the call's key %s", caller, rec.Key)
	}
	if !hostNodeInCallProject(rec.Project, string(in.Node)) {
		return "", fmt.Errorf("denied: step: node %q is not in the call's project", in.Node)
	}
	return caller, nil
}

// stepVerdict projects one walk result onto its #StepVerdict.
func stepVerdict(position int, res stepkit.CheckResult) spec.StepVerdict {
	v := spec.StepVerdict{Step: spec.Count(position), Observed: spec.CheckOutput{Stdout: res.CapturedValue}}
	switch res.Status {
	case spec.StatusPass:
		v.Outcome = "passed"
	case spec.StatusSkip:
		v.Outcome = "skipped"
	default:
		v.Outcome = "failed"
	}
	if res.Status != spec.StatusPass {
		v.Message = spec.Text(res.Message)
	}
	return v
}
