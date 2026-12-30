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
	return readRequest(row, headerJSON, request, new(any))
}

// readRequest is checkRequest, and decodes the request into dst: a field left out has the default of its definition.
func readRequest(row string, headerJSON, request []byte, dst any) error {
	if err := check("#CallHeader", headerJSON); err != nil {
		return err
	}
	return read("method."+row+".input", request, dst)
}

// CheckOutput is CheckInput for the answer.
func CheckOutput(method string, answer []byte) error {
	return check("method."+method+".output", answer)
}

// CheckCallerRequest is CheckInput for the request with which a plugin starts a method of a node (D-ROLE-7).
func CheckCallerRequest(method string, request []byte) error {
	return check("callerRequest."+method, request)
}

// check is the answer `invalid` to a message its definition refuses.
func check(definition string, message []byte) error {
	return read(definition, message, new(any))
}

// read is check, and decodes the message into dst.
func read(definition string, message []byte, dst any) error {
	if err := climodel.DecodeReceivedJSON(definition, message, dst); err != nil {
		return callerror.Errorf("invalid", "%s", err)
	}
	return nil
}
