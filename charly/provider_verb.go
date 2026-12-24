package main

import (
	"context"
	"fmt"
)

// builtinVerbBase gives a verb of this binary its class. Its Invoke is an error: the registry holds the word,
// and nothing here runs it.
type builtinVerbBase struct{}

func (builtinVerbBase) Class() ProviderClass { return ClassVerb }
func (builtinVerbBase) Invoke(context.Context, *Operation) (*Result, error) {
	return nil, fmt.Errorf("built-in verb is in-process only (no out-of-proc Invoke)")
}
