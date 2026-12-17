package main

import (
	"context"
	"testing"

	"github.com/opencharly/spec/spec"
)

// These fixtures exercise Charly's real provider registry and compiled adapter.
// They do not represent the deployment-plan command or candy implementations.
type typedDispatchTestVerb struct {
	word string
	run  func(spec.CheckContext, *spec.Step) spec.CheckOutput
}

func (v typedDispatchTestVerb) Reserved() string { return v.word }

func (v typedDispatchTestVerb) RunVerb(_ context.Context, cc spec.CheckContext, step *spec.Step) spec.CheckOutput {
	return v.run(cc, step)
}

type typedDispatchTestActor struct {
	typedDispatchTestVerb
	render func(*spec.Step, []string) (string, bool)
}

func (v typedDispatchTestActor) RenderProvisionScript(step *spec.Step, distros []string) (string, bool) {
	return v.render(step, distros)
}

func useCheckDispatchRegistry(t *testing.T, providers ...Provider) {
	t.Helper()
	prev := providerRegistry
	providerRegistry = newRegistry()
	t.Cleanup(func() { providerRegistry = prev })
	for _, p := range providers {
		if err := providerRegistry.register(p, originBuiltin); err != nil {
			t.Fatal(err)
		}
	}
}
