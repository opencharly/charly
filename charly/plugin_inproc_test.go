package main

import (
	"context"

	"testing"
)

// TestRegister_BuiltinVsBuiltinStillErrors pins the boundary of the per-word coexist
// skip: a BUILTIN registration colliding with an existing builtin is still a hard error
// (init() panics on it), so the skip cannot silently swallow a genuine builtin duplicate.
// Only an OUT-OF-PROCESS registration may coexist with — and be skipped by — a builtin,
// and a same-origin out-of-process re-registration is idempotent.
func TestRegister_BuiltinVsBuiltinStillErrors(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	if err := providerRegistry.register(stubIdemVerb{}, originBuiltin); err != nil {
		t.Fatalf("first builtin register: %v", err)
	}
	if err := providerRegistry.register(stubIdemVerb{}, originBuiltin); err == nil {
		t.Fatal("a builtin-vs-builtin duplicate must still error (init() fail-fast invariant)")
	}
	// An out-of-process registration on the same builtin-owned word is the sanctioned
	// coexist skip — no error.
	if err := providerRegistry.register(stubIdemVerb{}, "github.com/opencharly/plugin-kubevirt/candy/plugin-kubevirt"); err != nil {
		t.Fatalf("an out-of-process register on a builtin word must be a skip, got: %v", err)
	}
	// A SAME-ORIGIN out-of-process re-registration is idempotent (the same unit loaded
	// twice) — skipped, no error.
	const src = "github.com/test/same-origin-idem"
	if err := providerRegistry.register(namedVerbStub{word: "samesrcverb"}, src); err != nil {
		t.Fatalf("first out-of-process register: %v", err)
	}
	if err := providerRegistry.register(namedVerbStub{word: "samesrcverb"}, src); err != nil {
		t.Fatalf("a same-origin re-register must be idempotent, got: %v", err)
	}
	// A DIFFERENT out-of-process origin on the same word is still a real collision.
	if err := providerRegistry.register(namedVerbStub{word: "samesrcverb"}, "github.com/other/repo"); err == nil {
		t.Fatal("a different-origin collision on the same word must still error")
	}
}

// namedVerbStub is a minimal Provider for a registry test under an arbitrary word.
type namedVerbStub struct{ word string }

func (s namedVerbStub) Reserved() string   { return s.word }
func (namedVerbStub) Class() ProviderClass { return ClassVerb }
func (namedVerbStub) Invoke(context.Context, *Operation) (*Result, error) {
	return &Result{JSON: []byte(`{}`)}, nil
}
