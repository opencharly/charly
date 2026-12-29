// The `display` verb: observe the screen of the place the check runs in. The fields beside it, such as
// run_as and stdout, are spec's, not the verb's (D-VERB-3).
//
// params/cue_types_gen.go is generated from this file; params/params_test.go holds the two together.

package schema

import "github.com/opencharly/spec/schema"

// #DisplayCheck — what a check writes under `display`: one operation (D-VERB-4). None presses a key, moves a window or
// starts a program; an action on a screen is the command of a `run:` step (D-VERB-1).
#DisplayCheck: or([for _, a in #DisplayCheckAlt {a}])
#DisplayCheckAlt: {
	status:     {status!: {}}
	screenshot: {screenshot!: #DisplayScreenshot}
	window:     {window!: #DisplayWindow}
	clipboard:  {clipboard!: {}}
	surface:    {surface!: #DisplaySurface}
	screen:     {screen!: #DisplayScreen}
}

// #DisplayAccess — what the verb needs of the venue the check runs in: the compositor listens on sockets there, so core
// runs its tools for the verb (D-SCH-10, D-VENUE-2).
#DisplayAccess: ["exec"]

// #DisplayScreenshot — a picture of the whole screen. `artifact` is the file on charly's host that keeps it as PNG. The
// other fields say what the picture has to be: its size in bytes, its size in pixels as `1280x800`, more than one color,
// and a text that can be read on it.
#DisplayScreenshot: {
	artifact?:                schema.#AbsPath
	artifact_min_bytes?:      schema.#Count
	artifact_min_dimensions?: schema.#Text
	artifact_not_uniform?:    bool
	artifact_contains_text?:  schema.#Text
}

// #DisplayWindow — the open windows, or those with this application and this title.
#DisplayWindow: {app_id?: schema.#Text, title?: schema.#Text}

// #DisplaySurface — what the desktop itself draws beside the windows, such as a bar or a background: a surface of the
// layer shell, by its namespace. One that is moved off the screen is not present. The size is the one it has on the screen.
#DisplaySurface: {name?: schema.#Text, schema.#PresenceFields..., width?: schema.#Count, height?: schema.#Count}

// #DisplayScreen — an output that is switched on, by the name the compositor gives it. Its size is the room it has for
// windows: a screen of 3840x2160 pixels at scale 2 is 1920x1080.
#DisplayScreen: {name?: schema.#Text, schema.#PresenceFields..., width?: schema.#Count, height?: schema.#Count}
