## Placement default — EXTERNAL (out-of-tree, out-of-process)

NEW plugins default to the EXTERNAL placement: they live in their own repo, are composed
into projects via the `@github.com/<org>/<repo>/candy/<name>:<ref>` candy ref, and are
connected BY WORD at runtime (host-built `./cmd/serve` + go-plugin gRPC). No charly-module
import, no `compiled_plugins:` entry, no go.mod require — the boundary-law default (R:
a plugin reaches the kernel by resolving into an envelope a mechanism consumes).
`compiled_plugins:` (in-proc baking INTO the charly binary) is a per-charly-build choice for
CURATED kernel-adjacent builtins only; every existing entry is migration inventory toward
external, so author placement-agnostic (F8) and ship external first. The `source:` linkage form has one home:
`authoring-builtin-linkage.md`.

## One Provider, transport-invisible

Every reserved word — every kind, verb, deploy-target, step, builder, command, build — is served by ONE `Provider`
(`charly/provider.go`): `Reserved() string`, `Class() ProviderClass`, `Invoke(ctx, *Operation) (*Result,
error)`. A Provider is IN-PROCESS (a builtin, registered from `init()`) or OUT-OF-PROCESS (an external,
served over go-plugin gRPC). The registry (`providerRegistry`, `provider_registry.go`), the call sites, and
the bijection gate treat both identically — **the transport is invisible above the registry**. A
`check:` step's authored `<word>: <input>` verb sugar (desugared at parse time to the internal
`plugin`/`plugin_input` pair — authoring that pair directly is a hard load error) dispatches through
`runPluginVerb` → `providerRegistry.ResolveVerb(word)` → `Invoke`, whether the provider is compiled in or
out-of-process. A verb plugin declares its scalar-sugar `primary:` field both in its served capability and
in its candy manifest's `plugin:` block (`primary: {<word>: <field>}`).

**The `build` class (BUILD-ENGINE DISPATCH).** `ClassBuild` serves `build:box` + `build:generate`
(candy/plugin-build, COMPILED-IN): `charly box build` / `charly box generate` route through it; the host
constructs no generator. The plugin's Invoke (op `sdk.OpBuild`) **owns the podman drive** (the
build-order loop, per-image build lock via `kit.AcquireImageBuildLock`, `podman build`, push, and the
inline-merge gate) IN the candy — it imports only the sdk module. It reaches the host for what a sdk-only
candy cannot hold — `buildengine-scan-local` (local candy scan), `buildengine-connect-plugins` (registry plugin connect), and `buildengine-prep` (the render-seam-floor cache populate, which returns an EMPTY map; the host-fs prep itself lives plugin-side in candy/plugin-build). The resolved-project envelope + drive-model come from the plugin's own build-engine resolve reply (candy/plugin-build/resolve.go), NOT from `buildengine-prep`. The Containerfile
RENDER's host-coupled seams (RenderService, the builder resolves, ValidateEgress, EmitPluginOp, localpkg) via `HostBuild("render-seam", …)`, and `bake_plugin:` binary baking INLINE via `deploykit.EmitBakedPlugins` (no HostBuild). The layer merge is externalized to `verb:oci`
(candy/plugin-oci — no `HostBuild("merge")` seam). `build:box` runs the full drive; `build:generate` calls the SAME
plugin-side build-engine resolve with a generate-only parameter (NOT a `HostBuild("buildengine-prep")` argument
— that host leg takes `spec.ResolvedProjectRequest`, which has no generate-only field), and returns after the envelope
projection (no drive-model), renders the Containerfiles itself via `sdk/deploykit.Generator`
(the host renders nothing), and returns the written paths (no podman).
The host-builder KINDS (`buildengine-prep`, `render-seam`) are class-generic action nouns, never the provider
WORDS (the F11 uniform-API gate `TestNoSinglePluginAPISurface` forbids a provider word on that surface); `bake_plugin:` baking is inline (`deploykit.EmitBakedPlugins`), so it has NO host-builder kind. The
Containerfile RENDER DRIVE (`Generate` / `generateContainerfile`) is in `sdk/deploykit` (#67 — driven by
plugin-build over the envelope + the `render-seam` reverse legs); the host keeps ONLY the thin `buildengine-*` shards + `render-seam` (the loader, resolve, envelope projection and drive-model live plugin-side; the host renders no Containerfile). See `/charly-build:build` +
`/charly-build:generate`.

**In-proc reverse channel (compiled-in placement of HostBuild / the reverse channel).** A COMPILED-IN plugin
has no go-plugin broker, so it cannot dial the gRPC reverse channel an out-of-process plugin uses.
`inprocExecutorClient` (`charly/plugin_inproc_reverse.go`) implements `pb.ExecutorServiceClient` by delegating
DIRECTLY to a host-side `executorReverseServer` (no socket); `sdk.NewInProcExecutor` + `sdk.ContextWithExecutor`
thread it onto the Invoke context, and `sdk.ExecutorForInvoke(ctx, brokerID)` (ctx-first, broker-fallback) is
the ONE accessor a plugin's Invoke calls — so the plugin's reverse-channel code is byte-identical compiled-in
vs out-of-process (placement-invisible). It deliberately does NOT reuse `executorInvoker` (which stays
grpcProvider-ONLY — that interface is the discriminator routing external verbs to `ExternalPluginStep`, and a
compiled-in provider must not collide with it); the in-proc reverse channel is threaded by the build dispatch
inline. This is the general foundation the "every builtin routes through the reverse channel" direction needs;
its first consumer is the `build` class.


## Carry a safe error on a failed unary RPC

**When:** A unary RPC must report a known failure using the shared `#Error` contract.

**Do:** Match the failure at the boundary using its explicit classification. Return the matching
non-OK gRPC status with a sanitized `#Error` status detail, not a response body. Use only the
public code and message for that failure. Keep the underlying diagnostic on the host. An
unclassified backend error stays generic; a backend returning the same gRPC code does not classify it.

**Done when:** Run the generated client against the generated server. A direct call is not a
wire test: a failed unary RPC delivers a status, not its response body. Test all four cases:

- Explicitly unavailable: the client sees the matching status and decodes the approved code and
  message. Inject a recognizable diagnostic into the server-side error and assert that neither the
  outer status nor the details contain it.
- Do not add a detail to an existing error outcome unless the row defines one. Check the three
  controls against their existing status contract:
  - Unknown backend failure: even if its own status says `Unavailable`, the client sees only a
    generic failure.
  - Malformed request: the caller gets an invalid-input error.
  - Missing object: a valid request for an absent object gets a missing-object error.
