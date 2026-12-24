package main

// reserved_registry.go — the words a verb of the registry may not take.

import (
	"github.com/opencharly/spec/spec"
)

var (
	// authoredOpFieldSet — the keys every step arm and intent keyword owns
	// (#Step, spec.StepArmKeys). A check step's verb is the one key its arm
	// does not own, so a verb word equal to one of these could never be
	// written as a step verb; register() refuses it.
	authoredOpFieldSet = func() map[string]bool {
		m := map[string]bool{}
		for kw, keys := range spec.StepArmKeys {
			m[string(kw)] = true
			for _, k := range keys {
				m[k] = true
			}
		}
		return m
	}()
)
