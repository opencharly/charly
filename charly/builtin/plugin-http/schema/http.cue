// The `http` verb: what a server answers to one request. The fields beside it, such as run_as and timeout, are
// spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

_requestMethod: [string]: schema.#NativeRow
_requestMethod: {get: {native: "GET"}, post: {native: "POST"}, put: {native: "PUT"}, delete: {native: "DELETE"}, head: {native: "HEAD"}} @vocab(http)
_requestMethodWord: [for w, _ in _requestMethod {w}]

// #HttpStatus — an HTTP status code; a written value is always compared, never read as absent.
#HttpStatus: int & >=100 & <600

// #HttpRequestFields — the request, and what its answer must be.
#HttpRequestFields: {
	request_method: *"get" | or(_requestMethodWord)
	status?:        #HttpStatus
	body?:          schema.#Matcher
	header?: {[schema.#HeaderName]: schema.#Matcher}
	request_body?:    schema.#Text
	allow_insecure?:  bool
	follow_redirect: *true | bool // absent: a redirect is followed
	ca_file?:         schema.#AbsPath
}

// #HttpCheckAlt — the two forms of the check (D-VERB-8): an address, or an endpoint the check's stack provides.
#HttpCheckAlt: {
	url: {url!: schema.#Url, #HttpRequestFields...}
	endpoint: {endpoint!: schema.#Name, #HttpRequestFields...}
}

// #HttpCheck — what a check writes under `http`: exactly one of the forms.
#HttpCheck: or([for _, a in #HttpCheckAlt {a}])

// #HttpAccess — the accesses of its venue the verb needs (D-VENUE-2, D-SCH-10): `forward` to reach the
// server, and `exec` where the place's trusted certificate authorities are read for `https`.
#HttpAccess: ["forward", "exec"]
