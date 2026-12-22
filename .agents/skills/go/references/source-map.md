# Source map of `charly/`

Core's own files, by what they are for. The loader's files are in `loader.md`. A file of `spec`, `sdk` or a
plugin is documented in its own repository.

## The command line

| File | Purpose |
|---|---|
| `main.go` | The order of a run: the directory of `-C`, `--host`, the project, the grammar, the command |
| `command_line.go` | The options of `charly` itself, the directory a command runs in, and the root of its project (D-PROTO-16) |
| `provider_command_external.go` | The grammar of every command a plugin serves, and its `run` call |
| `host_exec.go` | `--host`: the same command on another machine |
| `cli_model_cmd.go` | `charly __cli-model`: the assembled command tree as JSON, for the docs and MCP generators |
| `plugin_cmd.go` | `charly __plugin list`: the words of the project with their plugins |
| `version.go` | The CalVer the build stamps |

## Plugins

| File | Purpose |
|---|---|
| `builtin_plugins.go`, `plugins_generated.go` | What the binary carries of each built-in plugin, and its registration (D-CORE-4) |
| `plugin_builtin_registration.go`, `plugin_describe.go` | Admission: what a plugin's `describe` says must equal what its candy says |
| `plugin_running.go` | One running instance per plugin and rev, started by the first call to it |
| `plugin_start.go` | Starting it: a process with two sockets and nothing else of core's (D-PROTO-2), or the copy the binary carries (D-PROTO-3) |
| `provider.go`, `provider_rows.go` | One call: its header, its deadline (D-PROTO-8), and the row of the method table it is |

## The host service

| File | Purpose |
|---|---|
| `internal/hostsvc/` | The service every plugin reaches core through: it checks the envelope and hands each row on |
| `plugin_host_service.go` | Core's answers to the rows, and the relay of a request to the owner of its key (D-ROLE-3) |
| `host_authorizer.go` | Which request a plugin may send (D-ROLE-7, D-PROTO-12) |
| `host_closure_row.go` | The `closure` row, and the walk over the declarations (D-PLUG-6) |
| `host_secret_row.go` | The `secret` store of `get` (D-CAP-10, D-SEC-1) |
| `host_project.go`, `host_env.go` | What a call header says of the project and the host |

## Everything else

| File | Purpose |
|---|---|
| `capability_gather.go` | What the stack of a deployment needs, uses and provides, for the solver |
| `build_publication.go` | Writing a finished build to the store |
| `readiness_config.go` | The deadlines of core's waits, read once |
| `internal/pluginsgen/` | The generator of the built-in plugins' files, run by `scripts/bootstrap-charly.sh` |

## The tests that hold the structure

| Test | Holds |
|---|---|
| `import_purity_test.go` | Core imports `spec`, the listed packages of `sdk` and vetted third-party modules (D-MOD-1), and re-exports nothing (D-LAW-1) |
| `no_concrete_kind_gate_test.go`, `no_substrate_word_switch_gate_test.go` | No code names a kind or branches on one (D-CORE-2) |
| `no_provider_ref_map_gate_test.go` | No code says which plugin serves a word |
| `internal/pluginsgen` `TestPluginsGenReproducible` | The generated files are the generator's output |
