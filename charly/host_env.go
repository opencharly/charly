package main

import (
	"encoding/json"
	"os"

	"github.com/opencharly/spec/spec"
)

// hostEnvJSON returns the marshalled spec.HostEnv (CharlyBin/Home/Version) core knows for the
// running invocation: os.Executable resolves to charly only in core (D-PROTO-2).
func hostEnvJSON() json.RawMessage {
	home, _ := os.UserHomeDir()
	charlyBin, err := os.Executable()
	if err != nil || charlyBin == "" {
		charlyBin = os.Args[0]
	}
	env, _ := marshalJSON(spec.HostEnv{CharlyBin: charlyBin, Home: home, Version: CharlyVersion()})
	return env
}
