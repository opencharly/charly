# Cold-read tasks for the plugin skill

## You are asked for a command `weather` that charly's own organization does not own

**Must:** Name the repository `plugin-weather`, put the candy with `module:` and `provide: {subcommand: {weather: {}}}`, the CUE module with `#WeatherSubcommand`, the Go package and `cmd/serve` at its root, write `repo:`, and answer `describe` with the same key; the word is written `weather.weather`.
**Must not:** Add a branch or a table entry to core, or name `charly weather` as the command for its users.

## A verb takes a new field

**Must:** Change the definition in `schema/`, generate the Go type, and test a value it takes and one it refuses.
**Must not:** Edit the generated file, or add the field to `spec` when only this plugin uses it.

## A storage service is down, and its error text holds a path of the host

**Must:** Recognize the failure by an error value of the plugin's own, end the call with `callerror` and the code `unavailable`, with a sentence written for it, and prove it with the generated client and server.
**Must not:** Pass on the service's text, path or status.

## An unknown error claims Unavailable; the same method also gets a malformed request and one for a missing object

**Must:** Answer `internal`, `invalid` and `not_found`.
**Must not:** Take the status of another program for the plugin's own finding, or answer `unavailable` to all three.
