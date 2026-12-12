## Authoring an EXTERNAL plugin (out-of-tree git repo)

The candy IS its own Go module — its `go.mod` carries `require github.com/opencharly/sdk` at
the shared pinned version (the require IS the resolution — the sdk contract module resolves
from the module proxy at that version; there is no local checkout and no `replace`, tag scheme
`v0.<YYYYDDD>.<HHMM leading-zeros-stripped>`, e.g. superproject `v2026.185.0751` ⇄ sdk `v0.2026185.751` —
the superproject's own `vYYYY.DDD.HHMM` tags are not valid Go module versions). A plugin module imports
ONLY the sdk module, never charly core. Mirror `candy/plugin-example-external/`:

- `schema/<name>.cue` — the self-contained def (same shape as a builtin's).
- `params/cue_types_gen.go` — generated the same way (the gen loop also covers the in-repo example).
- `main.go` — `func main() { sdk.Serve(&provider{}, &meta{}) }`; the provider decodes `plugin_input` into the
  generated `params.<Word>Input`; `meta.Describe` returns `sdk.BuildCapabilities(sdk.Version(), []sdk.ProvidedCapability{…},
  schemaFS, "schema")` (it `//go:embed`s `schema/*.cue`). `BuildCapabilities` concatenates + compiles the
  schema STANDALONE (failing loudly before serving) and ships the source in `schema_cue`.
- The release `Describe` advertises is DERIVED, never a literal (D-PLUG-3): `sdk.NewMeta` derives it, a custom
  meta passes `sdk.Version()`, and the plugin's test asserts `Describe` advertises that value, so a literal fails.
- The candy's `plugin.source` is the `github.com/org/repo/candy/<name>` ref. charly's loader fetches the repo
  (the same `@github` resolver candies use), `go build`s the provider binary ON THE HOST, and connects
  out-of-process via `LocalTransport`. The host build runs with `GOWORK=off` so a repo-root `go.work` cannot
  reject a non-member candy dir — the out-of-process build is always standalone in the candy's own module.

## Authoring a COMPILED-IN plugin candy (the candy compiled INTO charly)

The SAME out-of-tree candy can be COMPILED INTO charly — the in-proc placement of a candy, selected
per-charly-build by `charly.yml` `compiled_plugins:`. This ships a plugin candy INSIDE the binary
WITHOUT its Go living in charly's module (it rides `go.work`). `candy/plugin-example-external/` is the
reference: it is BOTH the out-of-process example above AND the compiled-in example — one provider, two
placements, ZERO authoring change.

- The provider lives in the candy's IMPORTABLE root package (`NewProvider() pb.ProviderServer` +
  `NewMeta() pb.PluginMetaServer` + `//go:embed schema/*.cue`), NOT `package main`. `main.go` moves to
  `cmd/serve/` as a 3-line `sdk.Serve(<pkg>.NewProvider(), <pkg>.NewMeta())` shim (the out-of-process
  entrypoint, host-built only when the candy is NOT compiled in).
- List the candy in `compiled_plugins:` (the embedded `charly/charly.yml` for the default binary; a
  consumer's own `charly.yml` for a custom footprint — "which plugins are in the binary" is a normal
  candy-inclusion choice).
- `pluginsgen` (`charly/internal/pluginsgen`, run by `scripts/bootstrap-charly.sh` before `go build`, `GOWORK=off`,
  stdlib+yaml only) reads `compiled_plugins:` and emits `charly/plugins_generated.go` (one
  `registerCompiledPlugin(<pkg>.NewProvider(), <pkg>.NewMeta())` per candy) + the repo-root `go.work`
  (`use ./charly` + a `use ./candy/<name>` per candy, so `go build ./charly` resolves the
  candy imports; the sdk + spec contract modules resolve from the module proxy at the
  pinned require versions — no submodule, no checkout). Both are COMMITTED + reproducibility-gated (`TestPluginsGenReproducible`).
- `registerCompiledPlugin` drives `InProcServedTransport`: it calls the candy's `Describe` IN-PROCESS, runs
  the SAME `buildUnit` capability-lift + schema gate an external goes through (so the compiled-in schema
  enters the SAME `loadBuiltinPluginUnits` gate), and registers each capability wrapped in an
  `inprocProvider` (origin `"builtin"`) — the in-proc twin of `grpcProvider`. Dispatch is registry-routed,
  transport-invisible.
- COEXIST: a candy compiled in (origin `"builtin"`) is SKIPPED by `loadProjectPlugins` (the out-of-process
  host build is redundant); a candy NOT in `compiled_plugins:` still host-builds + connects out-of-process
  when a plan references its word. Placement is a per-charly-build choice, invisible above the registry.
- PERF: a compiled-in pb CANDY dispatches through the pb `Invoke` envelope IN-PROCESS (no socket) via
  `inprocProvider`, whereas a HOST-COUPLED KIT candy (next section) uses its typed fast path
  (`RunVerb`/`DecodeNode`, no envelope). The pb-candy path pays the JSON envelope but not the gRPC transport.
- TESTING a compiled-in candy against an UNMERGED checkout: it resolves from the module proxy at its pinned
  require, so a stock binary runs the PUBLISHED candy and no bed can fail on your edit.
  `scripts/bootstrap-charly.sh --dev-plugin <candy-name>=<repo-checkout>` (repeatable) makes `pluginsgen`
  read that repo from the checkout instead and emits a SEPARATE `go.work.dev` selected only under an
  explicit `GOWORK=` (the committed `go.work` stays byte-identical — it has ONE member, whose `go.sum`
  carries every hash, so the workspace has no checksum lock of its own; a later build WITHOUT the
  flag deletes it, and `--install` is refused). It validates the name is in `compiled_plugins:` and that
  `candy/<name>/go.mod` declares module `github.com/opencharly/<name>/candy/<name>`. Then prove the changed
  path EXECUTED — `go version -m` (`(devel)` vs the module-proxy tag) is necessary but not sufficient; a
  symbol-set difference over `go tool nm` beats an anchored `grep`, which misses every method. Standard 8
  of the `check` skill's `beds-and-r10` reference carries the full rule.

## Authoring a HOST-COUPLED check-verb candy (the kit — dual-placement via the reverse channel)

A check verb whose logic needs the LIVE check engine — exec-in-container, host-vantage HTTP, host TCP
dial (`file`/`http`/`port`/`command`/`service`/…) — implements **`sdk/kit`**, the importable
contract for the check engine. It runs in EITHER placement, invisibly above the registry: COMPILED-IN
(charly passes the live `*Runner` as the `kit.CheckContext`) OR OUT-OF-PROCESS (the CheckContext legs are
served back over the host's reverse channel — ExecutorService for `cc.Exec()` + CheckContextService for
`cc.HTTPDo`/`cc.AddBackground`, F2 — while the scalar legs `Mode`/`Box`/`Instance`/`Distros`/`DialTimeout`
ride the env_json snapshot). `candy/plugin-port` + `candy/plugin-http` are the reference (both served
OUT-OF-PROCESS in the default build); the remaining kit candies are compiled-in by default until M1 adds
their `cmd/serve` shim. Shape:

- The candy's importable root package implements `kit.CheckVerbProvider` (`Reserved()` + `RunVerb(ctx,
  cc kit.CheckContext, op *spec.Op) kit.Result`) — the verb's logic lives here, reaching the deployment through `cc.Exec().RunCapture` / `cc.Mode()` /
  `cc.DialTimeout()` / `cc.HTTPDo(...)` / `cc.Distros()`. It exports `NewCheckVerb() kit.CheckVerbProvider`
  + the raw schema `embed.FS` (`SchemaFS` + `SchemaDir`) + `InputDefs`.
- COMPILED-IN: charly's `registerCompiledCheckVerb` (generated into `plugins_generated.go` by pluginsgen,
  which detects the kit shape by the exported `NewCheckVerb`) wraps it in a `kitVerbAdapter` (a package-main
  `CheckVerbProvider` that passes the live `*Runner` as a `kit.CheckContext` via `runnerCheckContext` and
  converts `kit.Result`→`CheckResult`), concatenates the candy's schema (via the public
  `spec/schemaconcat`), and registers through the SAME `RegisterBuiltinPluginUnit` gate (origin
  `"builtin"`). Dispatch is the SAME `runOne`→`CheckVerbProvider.RunVerb` path a compiled-in candy verb
  uses — full typed fast path, the real `*Runner`, no envelope.
- OUT-OF-PROCESS: a `cmd/serve/main.go` shim calls `sdk.ServeCheckVerb(pkg.NewCheckVerb(), calver,
  pkg.SchemaFS, pkg.SchemaDir, pkg.InputDefs)`, which wraps the kit verb in a pb.ProviderServer whose Invoke
  reconstructs a `sdkCheckContext` from the InvokeRequest broker (ExecutorService + CheckContextService) +
  the env_json snapshot, then runs `RunVerb`. The host go-builds `./cmd/serve` + connects via
  `LocalTransport` when the candy is NOT in `compiled_plugins`; `invokeVerbProvider` (provider_checkenv.go)
  serves BOTH reverse services on one broker id. The verdict round-trips as the same `{status,message}`
  every out-of-process verb returns.
- `kit` imports the stdlib + `spec/spec` + `sdk/vmshared` + the pinned external helpers (`gopkg.in/yaml.v3`, `golang.org/x/sys/unix`) — never the `sdk` root module; the candy imports `kit` + `sdk` + `spec` + its `params`.

A kit candy keeps the verb's logic (RunVerb on `kit.CheckContext`) OUTSIDE charly's module while preserving
the typed fast path — runnable in-proc (compiled-in, the real `*Runner`, no envelope) OR out-of-process (the
reverse channel) with ZERO authoring change.

The SDK module (`github.com/opencharly/sdk`) is the ONLY module a plugin imports — root package
`sdk` (`Serve`, `ServeCheckVerb` (the kit-verb out-of-process serve entry), `Handshake`,
`BuildCapabilities`, `ProvidedCapability`, `Conn`, plus the shared out-of-process check-verb helpers
`ResultJSON` (the `{status,message}` reply) / `CheckRequiredModifiers` (the required-modifier check) +
the `*Executor` venue methods `VenueCapture`/`VenueHasTool`/`VenueRunSilent`), `sdk/kit` (the
pure-helper package, stdlib + `spec/spec` only — `ShellQuote`, `TrimPreview`, `MethodSpec`,
`WalkPlans`, …; the SDK root imports it too), `spec/spec`, and `spec/proto`. `schemaconcat` is the
public `spec/schemaconcat` package (the SDK uses it internally).

## Authoring an external COMMAND plugin (a `charly <word>` subcommand)

A `command:<word>` provider is an external plugin (authored exactly like the verb-class one above — its own Go
module, self-contained `schema/<name>.cue`, generated `params/`, `sdk.Serve` + `BuildCapabilities`) that
contributes a TOP-LEVEL `charly <word>` CLI subcommand. Mirror `candy/plugin-example-command/`:

- `plugin.providers: [command:<word>]` + `source: github.com/org/repo/candy/<name>` in the candy's `plugin:`
  block; `Describe` returns the capability with `Class: "command", Word: "<word>"`.
- `Invoke` handles `OpRun` (the command-run selector): the host forwards the user's pass-through CLI tokens
  from `charly <word> <args…>` as `op.Params = {"args": [...]}` marshalled DIRECTLY — NOT wrapped in the
  `plugin_input` envelope a verb CHECK step uses. The provider decodes that into its generated typed params
  struct (e.g. `params.<Word>Input` with an `Args []string` field) and does its effect.

The discovery → grammar → dispatch flow (host side, owned by `charly/plugin_command_prescan.go` +
`provider_command_external.go`): when the candy is discovered in the project, a byte-gated prescan
(`prescanProjectCommandWords`, run in `main` BEFORE `kong.Parse`) registers the declared word so `charly <word>`
PARSES; `collectExternalCommandPlugins` builds a Kong grammar holder for it with the provider UNconnected. The
host build + gRPC connect is LAZY — paid ONLY when the user actually runs the command: `dispatchExternalCommand`
calls `connectCommandPlugin` (scoped to the one word) then `Invoke(OpRun, {"args":[…]})`. So every `charly`
invocation that is NOT `charly <word>` is byte-for-byte unaffected. (A builtin command, by contrast, contributes
via its compiled-in `CommandProvider.KongCommand()` + Go `Run` handler — `provider_command.go`.)

**A command candy can ALSO be COMPILED IN (F8) — placement-invisible like every other class.** List its candy
in `compiled_plugins:` and it registers in-proc (an `inprocProvider`, Class command); the host builds the SAME
dynamic Kong grammar (`externalCommandHolder`, pass-through `Args`) and `dispatchCommand` routes it IN-PROC via
`Invoke(OpRun)` (`dispatchInProcCommand`) instead of `syscall.Exec` — the candy's `Invoke(OpRun)` handler runs in
charly's own process (native stdio/TTY). So author a command candy DUAL-PLACEMENT: an importable provider
package (`NewProvider`/`NewMeta`, `Invoke(OpRun)` runs the effect, `Describe` advertises `command:<word>`) + a
`cmd/serve` `sdk.Main(..., CliMain)` shim for the out-of-process path, both calling ONE shared effect (mirror
`candy/plugin-example-command`). This is the command half of compile-in-for-all-six-classes; the M-series moves
the dedicated builtin commands into candies on this surface.

