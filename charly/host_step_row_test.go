package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// stepRowFixture registers a subcommand call whose caller serves it, a node in the call's project
// with a live venue, and two verbs: `stepok` passes and `stepbad` exits 1.
func stepRowFixture(t *testing.T, key string) (ctx context.Context, header []byte) {
	t.Helper()
	useCheckDispatchRegistry(t,
		kitVerbAdapter{kv: typedDispatchTestVerb{word: "stepok", run: func(spec.CheckContext, *spec.Step) spec.CheckOutput {
			return spec.CheckOutput{Stdout: "fine"}
		}}},
		kitVerbAdapter{kv: typedDispatchTestVerb{word: "stepbad", run: func(spec.CheckContext, *spec.Step) spec.CheckOutput {
			return spec.CheckOutput{ExitStatus: 1, Stderr: "broken"}
		}}},
	)
	const caller, project, node = "plugin-steprow", "proj-steprow", "web"
	recordCoreCall("c-steprow", key, project, node)
	recordProjectNodes(project, map[string]bool{node: true})
	hostAuthMu.Lock()
	hostCallerCaps[caller] = map[string]bool{key: true, "kind:pod": true}
	hostAuthMu.Unlock()
	release := hostVenues().Register(node, "kind:pod", &fakeExecutor{})
	t.Cleanup(func() {
		release()
		hostAuthMu.Lock()
		delete(hostCoreCalls, "c-steprow")
		delete(hostProjectNodes, project)
		delete(hostCallerCaps, caller)
		hostAuthMu.Unlock()
	})
	return withHostCaller(context.Background(), caller), []byte(`{"call_id":"c-steprow","key":"` + key + `","project":"` + project + `"}`)
}

func TestHostStepRowAnswersEachStepInOrder(t *testing.T) {
	ctx, header := stepRowFixture(t, "subcommand:check")
	payload := []byte(`{"node":"web","step":[{"check":"first","stepok":{}},{"check":"second","stepbad":{}},{"check":"third","nosuchverb":{}}]}`)
	out, err := hostStepRow(ctx, payload, header)
	if err != nil {
		t.Fatalf("step row: %v", err)
	}
	var got spec.StepOutput
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	want := []string{"passed", "failed", "skipped"}
	if len(got.Result) != len(want) {
		t.Fatalf("got %d verdicts in %s, want %d", len(got.Result), out, len(want))
	}
	for i, w := range want {
		if int(got.Result[i].Step) != i+1 || got.Result[i].Outcome != w {
			t.Errorf("verdict %d = step %d %q, want step %d %q (%s)", i, got.Result[i].Step, got.Result[i].Outcome, i+1, w, out)
		}
	}
}

func TestHostStepRowRefusesAFieldItDoesNotDefine(t *testing.T) {
	ctx, header := stepRowFixture(t, "subcommand:check")
	for _, field := range []string{"venue", "phase", "os", "endpoint", "check_input"} {
		payload := []byte(`{"node":"web","step":[{"check":"x","stepok":{}}],"` + field + `":{}}`)
		_, err := hostStepRow(ctx, payload, header)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid") || !strings.Contains(err.Error(), field) {
			t.Errorf("field %q: err = %v, want `invalid` naming the field", field, err)
		}
	}
}

func TestHostStepRowDeniesBeforeAnyStepRuns(t *testing.T) {
	ran := false
	cases := map[string]struct{ key, node string }{
		"a call that is not the run of a subcommand": {"kind:pod", "web"},
		"a node outside the call's project":          {"subcommand:check", "elsewhere"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, header := stepRowFixture(t, c.key)
			useCheckDispatchRegistry(t, kitVerbAdapter{kv: typedDispatchTestVerb{word: "stepok", run: func(spec.CheckContext, *spec.Step) spec.CheckOutput {
				ran = true
				return spec.CheckOutput{}
			}}})
			payload := []byte(`{"node":"` + c.node + `","step":[{"check":"x","stepok":{}}]}`)
			if _, err := hostStepRow(ctx, payload, header); err == nil || !strings.HasPrefix(err.Error(), "denied") {
				t.Fatalf("err = %v, want `denied`", err)
			}
			if ran {
				t.Fatal("a denied request ran a step")
			}
		})
	}
}

func TestHostStepRowNamesTheStepsACancellationLeftUnrun(t *testing.T) {
	ctx, header := stepRowFixture(t, "subcommand:check")
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	out, err := hostStepRow(ctx, []byte(`{"node":"web","step":[{"check":"a","stepok":{}},{"check":"b","stepok":{}}]}`), header)
	if err != nil {
		t.Fatalf("step row: %v", err)
	}
	var got spec.StepOutput
	if err := json.Unmarshal(out, &got); err != nil || len(got.Result) != 2 {
		t.Fatalf("decode %s: %v", out, err)
	}
	for i, v := range got.Result {
		if v.Outcome != "skipped" || !strings.Contains(string(v.Message), "not run") {
			t.Errorf("verdict %d = %q %q, want a skipped step naming that it did not run", i, v.Outcome, v.Message)
		}
	}
}
