package main

import (
	"encoding/json"
	"strings"

	"github.com/opencharly/spec/spec"
)

// checkResultFromVerb is the ONE conversion from a check verb's observation (#CheckOutput, D-ROLE-5)
// to the result the plan run carries and the ledger records. The verb reports what it observed
// (its exit status and output); status is pass on a zero exit and fail otherwise, and CapturedValue
// carries the observed body (the JSON of #CheckOutput.observed, else stdout).
func checkResultFromVerb(step *spec.Step, verb string, r spec.CheckOutput) spec.CheckResult {
	res := spec.CheckResult{Step: step, Verb: verb, Status: spec.StatusPass, CapturedValue: strings.TrimSpace(r.Stdout)}
	if r.Observed != nil {
		captured, err := json.Marshal(r.Observed)
		if err == nil {
			res.CapturedValue = string(captured)
		}
	}
	if r.ExitStatus != 0 {
		res.Status = spec.StatusFail
		res.Message = strings.TrimSpace(r.Stderr)
		if res.Message == "" {
			res.Message = strings.TrimSpace(r.Stdout)
		}
	}
	return res
}
