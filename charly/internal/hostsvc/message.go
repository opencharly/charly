package hostsvc

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"

	cueerrors "cuelang.org/go/cue/errors"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
)

// CheckInput holds the request of a method to the row that spec's method table has for it (D-PROTO-6). Decoding
// alone would drop a field the definition does not have.
func CheckInput(method string, request []byte) error {
	return check("method."+method+".input", request)
}

// checkRequest holds the header and the request of a row to their definitions (D-PROTO-6).
func checkRequest(row string, headerJSON, request []byte) error {
	if err := check("#CallHeader", headerJSON); err != nil {
		return err
	}
	return CheckInput(row, request)
}

// CheckOutput is CheckInput for the answer.
func CheckOutput(method string, answer []byte) error {
	return check("method."+method+".output", answer)
}

// CheckCallerRequest is CheckInput for the request with which a plugin starts a method of a node (D-ROLE-7).
func CheckCallerRequest(method string, request []byte) error {
	return check("callerRequest."+method, request)
}

// check reads the message strictly first: the schema library panics on bytes that are no JSON, and it accepts a field
// written twice with one value.
func check(definition string, message []byte) error {
	if _, err := jsontext.NewDecoder(bytes.NewReader(message)).ReadValue(); err != nil || !jsontext.Value(message).IsValid() {
		at := ""
		if wrong, ok := errors.AsType[*jsontext.SyntacticError](err); ok && wrong.JSONPointer != "" {
			at = " at " + string(wrong.JSONPointer)
		}
		return callerror.Errorf("invalid", "%s: no valid JSON, or a field twice%s", definition, at)
	}
	return Refused(definition, climodel.ValidateGenerated(definition, json.RawMessage(message)))
}

// Refused is the answer to a message its definition refuses. It names each place that is wrong and never the value
// there, which may be a secret (D-SEC-1).
func Refused(definition string, refusal error) error {
	if refusal == nil {
		return nil
	}
	if _, ok := errors.AsType[cueerrors.Error](refusal); !ok { // no message was judged
		return callerror.Errorf("invalid", "%s: %s", definition, refusal)
	}
	var wrong []string
	for _, e := range cueerrors.Errors(refusal) {
		reason, values := e.Msg()
		if len(values) > 0 {
			reason = "it has a value the definition does not allow"
		}
		if at := strings.Join(e.Path(), "."); at != "" {
			reason = at + ": " + reason
		}
		if !slices.Contains(wrong, reason) {
			wrong = append(wrong, reason)
		}
	}
	return callerror.Errorf("invalid", "%s: %s", definition, strings.Join(wrong, "; "))
}
