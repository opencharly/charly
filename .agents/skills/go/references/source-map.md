# Source map of `charly/`

Core's own files, by what they are for. The loader's files are in `loader.md`. A file of `spec`, `sdk` or a
plugin is documented in its own repository.

## The command line

| File | Purpose |
|---|---|
| `main.go` | The order of a run: the directory of `-C`, `--host`, the project, the grammar, the command |
| `command_line.go` | The options of `charly` itself, the directory a command runs in, and the root of its project (D-PROTO-16) |
| `provider_command_external.go` | The command words of every plugin in the grammar of `charly`, and the `run` call that starts one of them |
| `command_definition.go` | Reads the definition of a command from the module of its plugin, and checks that it follows the rules: one that does not is a load error (D-CLI-8) |
| `command_words.go` | Reads the words typed after a command word into the arguments of its call, and prints the command's help, both by its definition |
| `host_exec.go` | `--host`: the same command on another machine |
| `version.go` | The CalVer the build stamps |

## Plugins

| File | Purpose |
|---|---|
| `builtin_plugins.go`, `plugins_generated.go` | What the binary carries of each built-in plugin, and its registration (D-CORE-4) |
| `plugin_builtin_registration.go`, `plugin_describe.go` | Admission: what a plugin's `describe` says must equal what its candy says |
| `plugin_running.go` | One running instance per plugin and rev, started by the first call to it |
| `plugin_start.go` | Starting it: a process with two sockets and nothing else of core's (D-PROTO-2), or the copy the binary carries (D-PROTO-3) |
| `terminal_row.go` | The terminal of a running command: its input, its window, its signals and its exit status. It is that of the shell for a command somebody typed, and the calling plugin for one that `host_run_row.go` starts |
| `shared_result.go` | Work that several calls wait for: done once, and ended with the last of them |
| `provider.go` | One key of a running plugin, and the methods the plugin lists for it (D-PROTO-5) |
| `provider_rows.go` | One call of core to such a key: its header, its deadline (D-PROTO-8), and one case for each method core calls. `spec` defines the methods, in its `schema/method_table.cue` |

## The host service

| File | Purpose |
|---|---|
| `internal/hostsvc/` | The service every plugin reaches core through: it checks the envelope and hands each row on |
| `plugin_host_service.go` | Core's answers to the rows, and the relay of an api's call to its owner (D-ROLE-3) |
| `host_permit.go` | Whether a request is permitted at all, by the permissions `spec` gives its row in `schema/method_table.cue` and `schema/store.cue` (D-ROLE-7). Whether a plugin of another owner may list the row in its candy is decided when the project loads, by `mayList` in `closure_words.go` |
| `api_messages.go` | The messages of an api, held to the module of the plugin that owns it (D-API-1) |
| `call_nodes.go` | The nodes of a call: those of its project, then those of the local document as it stands, and while a load is validated its own (D-ROLE-7) |
| `host_authorizer.go` | Who asks, and for which call of core (D-PROTO-12) |
| `host_closure_row.go` | The `closure` row, and the walk over the declarations (D-PLUG-6) |
| `command_report.go` | The `command` store of `get`: every command, with the JSON Schema of its arguments (D-PROTO-25) |
| `host_run_row.go` | The `run` row a plugin sends: it starts a command, whose terminal is the plugin (D-PROTO-25) |
| `host_secret_row.go` | The `secret` store of `get`: which secrets the caller may read, those its candy lists, those its plugin made and the one of the display of a venue the call is given (D-CAP-10, D-ROLE-7), and `driverOf`, the driver the local document selects for a subsystem, such as the secret driver (D-DRV-1) |
| `host_secret_store.go` | The `secret` store of `put`, `delete` and `list`: which secrets the caller may store or delete, who may see their names, and the record of which plugin made each (D-ROLE-7, D-PROTO-20) |
| `host_config_row.go` | The `config` store of `get`: the section of the local document that is the caller's own, with the defaults of its plugin's schema (D-STORE-2, D-SCH-10) |
| `host_lock.go` | The lock of a store that every charly of the host writes, a file in the state root (D-LAW-6, D-PROTO-8) |
| `host_local_document_row.go` | The `local_document` store: who may ask, and the comparison and the write as one step (D-PROTO-19) |
| `host_driver_row.go` | `status` and `venue` of a deployment: the driver the host selects, and what core derives of the node for it (D-DRV-1, D-ROLE-7) |
| `call_project.go` | The project of a command and of every call made for it: that of the directory it runs in, with its plugins, its load and its digest (D-PROTO-16, D-LOAD-4) |

## Everything else

| File | Purpose |
|---|---|
| `readiness_config.go` | The bounds `spec/exec` takes for its waits, read once |
| `internal/repository/` | The files of a repository at a tag or a rev, fetched into the content store once (D-STORE-3, D-REF-11) |
| `internal/pluginsgen/` | The generator of the built-in plugins' files, run by `scripts/bootstrap-charly.sh` |
| `internal/builtinwords/` | Compares the plugins the binary carries with those D-PLUG-11 names. `release-binary.yml` publishes a binary only when it finds no difference |

## The tests that hold the structure

| Test | Holds |
|---|---|
| `import_purity_test.go` | Core imports `spec`, the listed packages of `sdk` and vetted third-party modules (D-MOD-1), and re-exports nothing (D-LAW-1) |
| `no_concrete_kind_gate_test.go`, `no_kind_switch_in_kernel_test.go`, `no_substrate_word_switch_gate_test.go` | No code names a kind or branches on one (D-CORE-2) |
| `no_provider_ref_map_gate_test.go` | No code says which plugin serves a word |
| `sdk_pin_parity_test.go`, `plugin_import_hygiene_test.go`, `workspace_test.go` | One version of `sdk` for core and its built-in plugins, no unused requirement of one, and one lock file |
| `internal/pluginsgen` `TestPluginsGenReproducible` | The generated files are the generator's output |
