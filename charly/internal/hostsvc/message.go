package hostsvc

import (
	"encoding/json"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
)

// CheckInput holds the request of a method to the row that spec's method table has for it (D-PROTO-6). Decoding
// alone would drop a field the definition does not have.
func CheckInput(method string, request []byte) error { return check(method+".input", request) }

// CheckOutput is CheckInput for the answer.
func CheckOutput(method string, answer []byte) error { return check(method+".output", answer) }

func check(definition string, message []byte) error {
	if err := climodel.ValidateGenerated("method."+definition, json.RawMessage(message)); err != nil {
		return callerror.Errorf("invalid", "%s", err)
	}
	return nil
}
