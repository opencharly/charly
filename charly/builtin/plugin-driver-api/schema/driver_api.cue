package schema

import "github.com/opencharly/spec/schema"

// #DriverApiType — the row of the capability type `driver_api` (D-CAP-2). A key is the word of a driver, so it is one
// the plugins of the host serve (D-DRV-2).
#DriverApiType: {
	key: schema.#DriverWord
	need: {}
	use: {}
}
