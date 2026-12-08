## Placement: builtin OR external, in-proc OR out-of-process — at deploy AND build time

Placement is a free, per-plugin choice, invisible above the registry: a provider runs EITHER compiled into
`charly` (a builtin, in-process) OR dynamically loaded from an out-of-tree candy (an external, out-of-process
over go-plugin gRPC), and the SAME provider works in either placement with ZERO authoring change. The strategic
direction is that every internal/builtin provider migrates external over time — so author every plugin
placement-agnostic from day one, and design it to work either way.

**Every class is placement-free** — kind, verb, deploy-target, step, builder, AND command are ALL
external-capable. An external (out-of-tree) COMMAND plugin contributes a `charly <word>` CLI subcommand
dispatched OUT-OF-PROCESS: the declared word is prescanned into the Kong grammar before parse, and the provider
is LAZY-connected on the first actual `charly <word>` invocation, which forwards the pass-through args via
`Invoke(OpRun)`. `builtinCommandBase.Invoke` returning "in-process only" is the BUILTIN command path ALONE (a
builtin command contributes via its static `KongCommand()` + Go `Run` handler and never serves itself
out-of-process) — NOT a class-level limit. Each class's leg differs by lifecycle phase: verb/deploy/step/
builder ride build (`OpEmit`/`OpResolve`) and/or deploy (`OpExecute`); command rides CLI invocation (`OpRun`);
a **kind** rides CONFIG LOAD (`OpLoad`) — its serving plugin is recognized + connected at config-PARSE by the
F4 prescan (`registerDeclaredKind` + `connectDeclaredKindPlugins`, re-entrancy-guarded), so a `kind: <word>`
entity whose plugin is NOT compiled in decodes via `runPluginKind` during load. Reference (out-of-process-only):
`candy/plugin-example-kind`; loader mechanism: `/charly-internals:go` (`plugin_prescan.go`).

**A plugin DECLARES its lifecycle PHASE (F9).** Beyond its class, a capability declares a `Phase` (the
`sdk.Phase*` set: `bootstrap → schema → load → build → runtime`, default `runtime`) via
`ProvidedCapability.Phase` over Describe — the ordered point at which the kernel loads/invokes it. The
**`bootstrap`** phase runs BEFORE config validation/migration: the kernel invokes a bootstrap plugin's
`OpBootstrap` on the RAW config bytes (`runBootstrapPhase`, in `LoadUnified` before the schema gate), applying
any transformed bytes it returns — so early-running capabilities (migrate, egress) can themselves be plugins.
Bootstrap plugins are **compiled-in only** (no validated config exists yet to discover an out-of-process
source). Reference: `candy/plugin-example-bootstrap` (a no-op returning the bytes unchanged). M15 (migrate) /
M16 (egress) move those in-core capabilities onto this phase machinery.

**A kind decode is FLAT or STRUCTURAL (F5).** A FLAT kind (the default) lands its `OpLoad` body OPAQUELY in
`uf.PluginKinds[disc][name]` (F4). A STRUCTURAL kind sets `ProvidedCapability.Structural = true` (the proto
`structural` field) in its Describe — its `OpLoad` returns a `spec.Deploy` (DeployNode) MEMBER TREE the host
folds into `uf.Deploy`, the SAME map the in-proc pod/candy decoders populate, so the entity participates in
deploy/check exactly like a builtin (the folded member goes through the SAME `validateDeploy`). This is the
channel that externalizes the structural kind decoders: **the deploy-substrate kinds
pod/vm/kubernetes/local (C2-substrate, candy/plugin-substrate — one provider serving all of them)** and
**the LAST one, the `candy` box⊻layer factory (C2-candy, candy/plugin-candy-kind)** — both COMPILED-IN. The
targetless `group:` kind is removed (`spec/schema/deploy.cue`); its members unroll onto the substrate node. The substrate consumer's TEMPLATE-map fold
arm: a substrate node in standalone-TEMPLATE shape (a bare `vm:`/`pod:` — no from:/image:, no members) folds
into the typed map `uf.Pod`/`uf.VM`/`uf.Kubernetes`/`uf.Local`, alongside the deploy-shape fold into
`uf.Deploy`; candy folds into `uf.Box` (image) / `uf.Candy` (layer). So EVERY authoring kind is plugin-served:
the `#Node` disjunction has ZERO built-in arms (`#Node: {...}` — a structural gate only) and `spec.KindWords`
is EMPTY. (candy's bootstrap-critical box⊻layer routing — candyIsImage + buildCandy — STAYS core: the
discovered-candy pre-check calls it directly, and the COMPILED-IN candy plugin registers at init before any
load, so there is no bootstrap cycle. candy is `Structural:false` — it nests no deploy members — and routes
to the host's foldCandyKind by an explicit disc branch.)

**AUTHORED-member INPUT-threading (the enabler that makes group/substrate externalization real).** A
structural kind's whole POINT is preserving the node's AUTHORED resource-member children (peers, nested
pod-in-pod, cross-member `${HOST:…}` checks) — but they CANNOT ride `op.Params`: that JSON is unified against
the plugin's CLOSED `#<Kind>Input` def, which the member subtree would violate. So the HOST pre-decodes the
authored member children via the SAME `sdk/loaderkit.BuildDeployNode` recursion the builtin path uses,
reached through the ProjectLoader seam (`loaderkit.BuildResourceMemberChildren` — ONE member-decode source of
truth, C4) and threads the decoded subtree to
`OpLoad` via `op.Env` (`spec.StructuralKindLoadEnv{Members}`). The plugin decodes only its kind-specific scalar
body from `op.Params` and ATTACHES the host-threaded members to its `spec.Deploy` reply — Members for a
targetless structural kind, Children for a workload — so the reconstructed `uf.Deploy` entry carries the
authored member tree unchanged; the `check-group` bed and the `TestExternalStructKind_StructuralDecode` test
both prove it (`${HOST:…}` refs survive as literals, resolved later by tree position). A
FLAT kind carrying member children is a HARD error (never a silent drop). The parser admits sub-entity children
under a recognized external STRUCTURAL kind (`externalKindMayNestMembers`), core non-resource kinds stay guarded.
Reference (out-of-process-only): `candy/plugin-example-structkind` (decodes deploy-config scalars from
`op.Params`, attaches host-threaded members); the host fold is `runPluginKind` (`/charly-internals:go`); the
byte-equivalence witness is `TestExternalStructKind_StructuralDecode`. A structural kind with no deploy traits is
targetless by construction (the loader sets a node's target from its kind's deploy traits), so it can be loaded and
folded but never deployed: DESIGN admits no targetless node (spec#105). Its former runtime bed `check-structkind` was
retired for that reason (opencharly/charly#1348).

**Rich-value variant (C2-substrate + C2-candy — the HOST-pre-decode+ECHO case).** The `op.Params`-decode above
works for a kind whose value is SCALAR-simple (group's `#GroupInput`). The substrate kinds
(pod/vm/kubernetes/local) AND the `candy` box⊻layer factory have a RICH, core-referencing value
(`#Vm`/`#Deploy`/`#LibvirtDomain`/`#Candy`/`#Box`/… with host-canonicalized shorthand like `tunnel:`/`port:`)
that a plugin CANNOT re-decode soundly from `op.Params` nor validate with a self-contained schema. So
candy/plugin-substrate AND candy/plugin-candy-kind use the `spec.StructuralKindLoadEnv.Standalone` channel: the
HOST pre-decodes the WHOLE CANONICAL node via the core loader (`buildDeployNode` deploy / `decodeNodeValue`
template for substrate; `candyIsImage` + `buildCandy` for candy — the bootstrap-critical routing that STAYS
core), validates its value host-side against the `#<Kind>Value` / `#CandyValue` def its capability
declares (`validateKindValueCUE`, which resolves that def through the COMPOSED schema — base plus
every served plugin unit — so a kind body may live in the owning plugin's own CUE module), and
threads the canonical result via `op.Env`; the plugin is a PURE ECHO
(`InputDef:""`, no `validateAuthoredPluginInput`), and the host folds the echo into `uf.Deploy` (deploy) / the
typed template map `uf.Pod`/`uf.VM`/… (template) / `uf.Box` (candy-image) / `uf.Candy` (candy-layer).
Byte-equivalence over ALL shapes: `TestSubstrateKind_BothShapesByteEquivalent` +
`TestCandyKind_BothShapesByteEquivalent` (against the direct core decode) + box validate across all repos (candy
is THE core entity) + the `check-substrate` runtime bed. References: `candy/plugin-substrate`,
`candy/plugin-candy-kind` (distinct from `candy/plugin-candy`, the `command:candy` CLI plugin).

**A kind may serve a DEEP `OpValidate` check (F7/C8).** Beyond the static CUE input-def gate the host always
runs (`validateAuthoredPluginInput` — unifies the body against the served `#<Kind>Input`), a kind that sets
`ProvidedCapability.Validates = true` (the proto `validates` field) ALSO serves `OpValidate`: at load, the host
dispatches `Invoke(OpValidate)` with the body, and the plugin returns `spec.Diagnostics` (`{Items: [{Severity,
Message, Path}]}`) — any error-severity item FAILS the load with the messages. Use it for checks CUE cannot
express (cross-field invariants, semantic rules). Reference: `candy/plugin-example-kind` (rejects the sentinel
`marker: INVALID`); dispatch is `runPluginKind` (`/charly-internals:go`).
See "Authoring an external COMMAND plugin" below.

- **The perf invariant that makes placement free.** A builtin dispatches through its typed in-proc fast path
  (`CheckVerbProvider.RunVerb` / `KindProvider.DecodeNode` / `DeployTargetProvider.ResolveTarget` /
  `StepProvider.Emit*`) and NEVER marshals the Op into the serializable `Invoke`
  envelope; the JSON envelope (`marshalJSON`) is paid ONLY out-of-process. Choosing builtin therefore costs no
  envelope tax — placement is a free build/deploy decision, not a performance trade-off. Locked by
  `TestPerfGate_BuiltinVerbsSkipEnvelope` + `BenchmarkVerbTypedDispatchFork` (0-alloc) vs
  `BenchmarkVerbEnvelopeMarshal` (`provider_bench_test.go`).
- **Plugin↔plugin + host-build (F10).** A plugin running WITH a reverse channel (deploy/step/check/build —
  any Invoke the host stands a broker up for) can call BACK to the host to invoke ANOTHER plugin or request a
  host-side build, via the `sdk.Executor`: `InvokeProvider(class, word, op, params, env)` — the host resolves
  the peer in the registry and Invokes it on the caller's behalf (threading the SAME venue executor into an
  out-of-process target over a nested broker — the host is the dispatch broker, since it owns the registry);
  and `HostBuild(kind, spec)` — the host runs the registered host-builder for `kind` — registered kinds
  today (the count drifts per cone; `git grep 'registerHostBuilder(' charly/*.go` resolving the registered builder-kind constants is the authoritative list). The build/render-relevant ones: the `buildengine-*` kinds (`buildengine-prep` et al. — the thin host shards the candy's plugin-side build-engine resolve reaches: the local scan, the registry plugin connect, and the render-seam-floor cache populate; there is no fat `build-prep`/`build_resolve_host.go` seam: its loader+prep+envelope+drive-model resolve all live plugin-side), `render-seam` (the #67 render's host-coupled seams: RenderService,
  builder resolves, ValidateEgress, EmitPluginOp, localpkg). `bake_plugin:` baking is INLINE via `deploykit.EmitBakedPlugins` (no `bake-plugins` host-builder exists: no HostBuild is used). The rest: `overlay`
  (the pod overlay build), `step-emit` (host-coupled step fragments), `plugin-binary`
  (the F10 plugin host build), `cli` (run-any-charly-command
  reentry), `validate-project-checks`, `remote-image-resolve`, `box-fetch-resolve` (`hostprobe` has no host-builder — doctor's hostfacts.go is plugin-side, reached by peer InvokeProvider to verb:gpu/verb:credential; `retention-defaults` resolves plugin-side via loaderkit; `feature` enumerates the project plugin-side via loaderkit; `render-service` is an InvokeProvider call; `config-resolve` self-serves via loaderkit)
  (config-persist has no host-builder: persist lives in candy/plugin-vm/vm_host_persist.go), the `deploy-*-resolve` / `resolve-target-add` / `deploy-node-del-dispatch` / `deploy-plugins-connect` / `deploy-from-box` family (`deploy-members-*` has no host-builder — candy/plugin-fleet calls sdk/deploykit.BringUpMembers/TearDownMembers directly), the `loader-*` and `pod-*` (lifecycle verbs) and `pod-config-*` families, `arbiter-bracket-acquire` + `-release`, `construct-step`, `check-load-plugins`,
  `check-bed-gpu-prereq` (the ONE narrow host seam the check-bed path needs; every other responsibility lives in candy/plugin-check/bed_session.go), `check-run`. The build engine in core is tracked migration
  inventory, not permanent core: the box-build podman drive lives in candy/plugin-build, and the
  Containerfile render drive lives in `sdk/deploykit` (driven by plugin-build over the envelope + the
  `render-seam` reverse legs), so the host renders nothing. This is the shared-capability
  seam: a SHARED plugin (egress, k8s-gen, arbiter) is "a plugin others invoke", never "kept in core".
  Reference: `candy/plugin-example-dispatch`; mechanism: `/charly-internals:install-plan`
  (`plugin_dispatch_reverse.go`).
- **Deploy time.** An external deploy-target provider runs its full Add/Test/Update/Del lifecycle over the
  host-served executor reverse channel — the plugin applies the deployment's ops on the real venue it cannot
  hold across the process boundary (`OpExecute`), and the host records the returned teardown ops to the ledger.
  A bed/deploy that uses an external deploy SUBSTRATE word is recognized at config-PARSE time (before the
  provider connects) and routed host-side by the shared check classifier. **A substrate may ALSO bring its OWN
  host-side venue LIFECYCLE + PRERESOLVE (F6):** a `class:deploy` capability declaring `Lifecycle=true` /
  `Preresolve=true` is read at plugin-connect into plain `hasLifecycle`/`hasPreresolve` booleans threaded
  through `pluginDeployTarget` (`charly/unified_targets.go`, S3b) and `candy/plugin-fleet`'s generic
  `Invoke(OpDeployDispatch)` — no separate wire-backed lifecycle/preresolve object is registered at
  plugin-load (`charly/substrate_lifecycle_grpc.go` and `charly/deploy_preresolve.go` do not exist).
  `candy/plugin-fleet`'s `lifecycleInvoke`/`preresolveSubstrate` (`deploy_target.go`) reach the substrate's
  `OpPrepareVenue`/`OpStart`/`OpStop`/`OpStatus`/`OpRebuild`/`OpPreresolve` via its OWN
  `sdk.Executor.InvokeProvider(class:"deploy", word, op, …)` (S1) — the SAME PLUGIN↔PLUGIN dispatch every
  other peer-invoke uses. `OpPrepareVenue` still returns a `spec.VenueDescriptor` the host re-materializes
  into a real executor (the live executor never crosses the wire), and `OpPreresolve` still returns the
  opaque `DeployVenue.Substrate` payload, generalizing the in-core kubernetes preresolvers. Reference
  (out-of-process-only): `candy/plugin-example-lifecycle`; mechanism: `/charly-internals:install-plan`
  (`plugin-fleet/candy/plugin-fleet/deploy_target.go`). This is the channel M4 reuses to externalize the pod/vm lifecycles. An external **`run:` plugin verb /
  step** composed INSIDE a deploy (a `local:`/`vm:` target, where the install runs ON the target, not baked
  into an image) likewise EXECUTES at deploy: it lowers to an `ExternalPluginStep` IR node which the external
  `local:`/`vm:` deploy walk reaches as a host-engine step over `RunHostStep`, where the shared `invokeExternalStep`
  dispatch (`charly/plugin_executor_reverse.go`, S4/C4) `Invoke(OpExecute)`s over the PLUGIN↔PLUGIN
  `InvokeProvider` leg (a nested reverse channel delegating to the SAME venue executor), so the plugin runs
  its deploy-context effect on the target and RETURNS its teardown `ReverseOp`s, which the host records to
  the ledger and replays at `charly deploy del` (record-and-replay, the SAME `spec.DeployReply` wire the
  deploy-substrate dispatch uses — C4). Only an EXTERNAL provider is routed there (the `executorInvoker` discriminator,
  satisfied SOLELY by the out-of-process `grpcProvider`); a builtin `ProvisionActor` verb keeps its in-proc
  shell path. So the verb/step class is external-capable at BOTH build (`OpEmit`, next bullet) AND deploy
  (`OpExecute`), placement-agnostic. Detail → `/charly-internals:install-plan` (the `pluginDeployTarget`
  lifecycle + the `ExternalPluginStep` IR kind + the `OpExecute` reverse channel).
- **Build time.** `charly box build` / `charly box generate` connect the project's external plugin candies during
  image generation, so a plugin EXECUTES at build to emit its Containerfile contribution, placement-agnostically
  (a builtin in-proc, an external over gRPC) — and BOTH the verb/step leg AND the builder leg ride the SAME
  connect seam, class-agnostically:
  - a `run:` plugin **verb / step** returns a Containerfile fragment via `OpEmit` → `spec.EmitReply.Fragment`,
    spliced verbatim into the Containerfile (egress-validated).
  - a **builder** (`ClassBuilder`) returns a multi-stage build via `Invoke(OpResolve)` → `spec.BuilderResolveReply`:
    its `Stage` (a `FROM <ref> AS <name>` block) is spliced PRE-main-FROM, its `CopyArtifacts`+`CopyBinary`
    (`COPY --from=<stage> …`) POST-main-FROM, and an INLINE builder's `InlineFragment` in-candy. This serves BOTH
    the four DETECTION-builders (pixi/npm/aur/cargo — selected by a candy's detect files, rendered via the shared
    `sdk/kit.BuilderResolve`, C10) AND an out-of-tree builder a candy selects with `external_builder: <word>`.
    This is the build-time BUILDER leg — the multi-stage counterpart of the verb/step OpEmit leg, so `builder` is an
    external-capable class at build too (alongside verb/kind/deploy/step). The `command` class has no build-time
    leg — a command dispatches at CLI invocation, not at build — and is external-capable THERE via `Invoke(OpRun)`
    (the Placement paragraph above), so EVERY class (kind/verb/deploy/step/builder/command) is external-capable.
  This is keeper-authorized build-time execution of host-built plugin code: a project's composed external
  plugins run as host code during its image builds. Detail → `/charly-build:generate` + `/charly-internals:generate-source`.

