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

func check(definition string, message []byte) error {
	var held any
	return Refused(climodel.DecodeReceivedJSON(definition, message, &held))
}

// Refused is the answer to a message its definition refuses. The refusal names the definition and each place that is
// wrong, and never the value there (D-SEC-1).
func Refused(refusal error) error {
	if refusal == nil {
		return nil
	}
	return callerror.Errorf("invalid", "%s", refusal)
}
