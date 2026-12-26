package schema

import "github.com/opencharly/spec/schema"

// #EndpointType — the row of the capability type `endpoint` (D-CAP-2). Under `provide:` a node says where its
// software is reached (D-CAP-8), and under `need:` or `use:` which protocol it wants to speak there.
#EndpointType: {
	key:     schema.#Name
	need:    #EndpointNeed
	use:     #EndpointNeed
	provide: schema.#Endpoint
}

// #EndpointNeed — the protocol that the node speaks with the endpoint.
#EndpointNeed: {protocol!: schema.#ProtocolWord}
