package schema

import "github.com/opencharly/spec/schema"

// #SecretType — the row of the capability type `secret` (D-CAP-2). Its value comes from the secret driver the
// local document selects, so no node provides one (D-SEC-1), and an entry never holds a value.
#SecretType: {
	key:  schema.#Name
	need: {}
	use:  #SecretUse
}

// #SecretUse — `src` is the host file the value is read from, instead of the secret driver (D-SEC-1). A file
// the host lacks leaves the use unbound (D-CAP-1).
#SecretUse: {
	src?: schema.#HostPath
}
