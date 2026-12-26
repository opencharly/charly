package hostsvc

import (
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

// check reads the message as spec's climodel reads a received message (D-PROTO-6): no valid JSON, a field twice, a
// field the definition does not have or a value it does not allow is refused, and the answer names each place that is
// wrong and never the value there, which may be a secret (D-SEC-1).
func check(definition string, message []byte) error {
	var held any
	if err := climodel.DecodeReceivedJSON(definition, message, &held); err != nil {
		return callerror.Errorf("invalid", "%s", err)
	}
	return nil
}

// Refused is the answer to a message its definition refuses: climodel names the definition and each place that is
// wrong, and never the value there.
func Refused(refusal error) error {
	if refusal == nil {
		return nil
	}
	return callerror.Errorf("invalid", "%s", refusal)
}
