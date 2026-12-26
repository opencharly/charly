// The `cdp` verb: observe a browser through the DevTools endpoint its stack provides. The fields beside it,
// such as stdout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #CdpCheck — what a check writes under `cdp`: the operation `status`, `tab`, `text` or `screenshot`.
#CdpCheck: or([for _, a in #CdpCheckAlt {a}])
#CdpCheckAlt: {
	status:     {status!: #CdpCheckEndpoint}
	tab:        {tab!: #CdpCheckEndpoint}
	text:       {text!: #CdpCheckText}
	screenshot: {screenshot!: #CdpCheckScreenshot}
}

// #CdpAccess — what the verb needs of the venue the check runs in: the browser listens on a port there, which
// core forwards to the plugin (D-SCH-10, D-VENUE-2).
#CdpAccess: ["forward"]

// The browser is named by the endpoint the stack provides for it (D-CAP-8). A `url` is loaded in a page of
// the check's own, which is gone when the check ends (D-VERB-1).
#CdpCheckEndpoint:   {endpoint!: schema.#Name}
#CdpCheckText:       {endpoint!: schema.#Name, url!: schema.#Url}
#CdpCheckScreenshot: {endpoint!: schema.#Name, url?: schema.#Url}
