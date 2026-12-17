package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// These tests assert the core's routing and execution contract. Rendered shell
// syntax for real package/service/file/etc. belongs to their owning candies.
func TestRenderProvisionScript(t *testing.T) {
	step := &spec.Step{Check: "fixture provision", Verb: "fixture-act", Input: map[string]any{"name": "item"}}
	actor := typedDispatchTestActor{
		typedDispatchTestVerb: typedDispatchTestVerb{word: step.Verb},
		render: func(got *spec.Step, distros []string) (string, bool) {
			if got != step || !slices.Equal(distros, []string{"fixture-distro"}) {
				t.Fatalf("renderer received step=%+v distros=%v", got, distros)
			}
			return "printf item", true
		},
	}
	useCheckDispatchRegistry(t,
		kitVerbActAdapter{kitVerbAdapter: kitVerbAdapter{kv: actor}, pa: actor},
		kitVerbAdapter{kv: typedDispatchTestVerb{word: "fixture-observe"}},
	)
	if got, ok := resolveProvisionScript(step, []string{"fixture-distro"}); !ok || got != "printf item" {
		t.Fatalf("actor result = %q, %t", got, ok)
	}
	for _, word := range []string{"fixture-observe", "fixture-absent"} {
		if got, ok := resolveProvisionScript(&spec.Step{Check: word, Verb: word}, nil); ok || got != "" {
			t.Errorf("%s unexpectedly rendered: %q, %t", word, got, ok)
		}
	}
}

func TestRunProvisionActDispatch(t *testing.T) {
	actor := typedDispatchTestActor{
		typedDispatchTestVerb: typedDispatchTestVerb{word: "fixture-act"},
		render: func(_ *spec.Step, _ []string) (string, bool) {
			return "printf item", true
		},
	}
	useCheckDispatchRegistry(t,
		kitVerbActAdapter{kitVerbAdapter: kitVerbAdapter{kv: actor}, pa: actor},
		kitVerbAdapter{kv: typedDispatchTestVerb{word: "fixture-observe"}},
	)
	const script = "printf item"
	for _, tc := range []struct {
		name string
		mode spec.CheckRunMode
		exit int
		want spec.Status
		msg  string
	}{
		{"pass", spec.CheckModeLive, 0, spec.StatusPass, "applied"},
		{"fail", spec.CheckModeLive, 1, spec.StatusFail, "exit 1: boom"},
		{"no running target", spec.CheckModeBox, 0, spec.StatusSkip, "no running target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fe := &fakeExecutor{responses: []fakeResponse{{matchPrefix: script, exit: tc.exit, stderr: "boom"}}}
			r := hostVerbResolverFor(fe, tc.mode)
			step := &spec.Step{Check: "fixture provision", Verb: "fixture-act"}
			got, ok := r.RunProvisionAct(context.Background(), step, step.Verb)
			if !ok || got.Status != tc.want || !strings.Contains(got.Message, tc.msg) {
				t.Fatalf("act = %+v, %t; want %v (%s)", got, ok, tc.want, tc.msg)
			}
			if tc.mode == spec.CheckModeBox {
				if len(fe.calls) != 0 {
					t.Fatalf("box mode attempted execution: %v", fe.calls)
				}
			} else if len(fe.calls) != 1 || fe.calls[0] != spec.WrapContainerCommand(script) {
				t.Fatalf("want one wrapped act call, got %v", fe.calls)
			}
		})
	}
	for _, word := range []string{"fixture-observe", "fixture-absent"} {
		r := hostVerbResolverFor(&fakeExecutor{}, spec.CheckModeLive)
		if got, ok := r.RunProvisionAct(context.Background(), &spec.Step{Check: word, Verb: word}, word); ok {
			t.Errorf("%s unexpectedly acted: %+v", word, got)
		}
	}
}
