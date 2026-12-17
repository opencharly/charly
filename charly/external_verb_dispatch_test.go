package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// fakeExternalVerb is an OUT-OF-PROCESS-style verb Provider: a real Provider for a live
// verb word that is NOT a CheckVerbProvider (it has no typed in-proc RunVerb dispatch
// path), exactly the shape a verb takes once its implementation moves out-of-tree. It
// records the Operation it is handed so the test can prove the call reached it.
type fakeExternalVerb struct {
	reply     string
	gotWord   string
	gotParams []byte
}

func (f *fakeExternalVerb) Reserved() string     { return "kube" }
func (f *fakeExternalVerb) Class() ProviderClass { return ClassVerb }
func (f *fakeExternalVerb) Invoke(_ context.Context, op *Operation) (*Result, error) {
	f.gotWord = op.Reserved
	f.gotParams = op.Params
	return &Result{JSON: []byte(f.reply)}, nil
}

// TestInvokeVerbProvider_ExternalCharlyVerb proves the external-charly-verb dispatch: a live
// verb word whose provider is OUT-OF-PROCESS (not a CheckVerbProvider) is dispatched via
// invokeVerbProvider as the `check` row (#CheckInput -> #CheckOutput) with the step's input as
// `config`.
func TestInvokeVerbProvider_ExternalCharlyVerb(t *testing.T) {
	r := hostVerbResolverFor(nil, spec.CheckModeBox)
	fake := &fakeExternalVerb{reply: `{"stdout":"saw-op"}`}

	step := &spec.Step{Verb: "kube", Input: map[string]any{"method": "nodes", "namespace": "demo"}}
	out, err := r.invokeVerbProvider(context.Background(), fake, "kube", step)
	if err != nil {
		t.Fatalf("invokeVerbProvider: %v", err)
	}
	if out.Stdout != "saw-op" {
		t.Fatalf("stdout=%q, want saw-op (the check reply decode)", out.Stdout)
	}
	if fake.gotWord != "kube" {
		t.Fatalf("provider saw word %q, want kube", fake.gotWord)
	}

	// The provider received the #CheckInput envelope carrying the step's input as config.
	var seen spec.CheckInput
	if err := json.Unmarshal(fake.gotParams, &seen); err != nil {
		t.Fatalf("params_json is not the #CheckInput: %v", err)
	}
	if seen.Config["method"] != "nodes" || seen.Config["namespace"] != "demo" {
		t.Fatalf("plugin saw Config %v, want method=nodes namespace=demo", seen.Config)
	}
}
