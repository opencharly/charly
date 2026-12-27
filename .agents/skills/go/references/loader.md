# The loader

Core reads a project in the stages DESIGN gives it (D-LOAD-1), each stage a file of `charly/`. This page
says where each stage is and what it hands on; what each must do is DESIGN's.

| Stage | File | Gives |
|---|---|---|
| Read | `project_read.go`, `read_refs.go`, `directive_form.go` | the root project and every project its imports reach, each once, as raw documents; the error of a directive in another form shows the form to write (D-SCH-5) |
| Register | `project_register.go`, `project_words.go`, `host_closure_row.go`, `closure_words.go` | every plugin of the load as data, and for each project the plugins its words resolve to |
| Schema | `document_schema.go` | the document schema of a scope: core's tag tables and the CUE module of each of its plugins |
| Parse | `document_parse.go`, `document_words.go` | nodes and directives with their place, and the words each document writes |
| Link | `project_link.go`, `project_stack.go`, `project_defaults.go` | every reference bound to its node, an order without cycles, the bodies with their defaults |
| Validate | `project_judge.go`, `project_rules.go`, `project_load.go`, `project_verdict.go` | each body judged by the schema, by core's own rules and by its kind's `validate`, and the verdict kept in the store |
| Resolve | `project_load.go` | a node's value, from its kind's `resolve`, once per load |

## The types that carry a load

- **`projectRegistry`** is what Register finds. `openProject(dir, …)` returns it without parsing a
  document, so a command is found without loading the project. The load runs before the command starts, and one that
  fails does not stop it. An empty `dir` means outside a
  project, and the local document stands in its place (D-PLUG-5).
- **`servingPlugin`** is one plugin at one rev: its tree, its keys, the keys as a document writes them
  (D-PLUG-7), and the apis and secrets its candy lists (D-CAP-5, D-CAP-10). It is data; no plugin has run.
- **`loadedProject`** is the parsed and linked project. `loadThis` gives the one of this process.

## Which plugin serves a word

There is no process-wide table of words. A word resolves in a scope: the project's own plugin first, then its
`plugin:` entry, then the one version the scope reaches, then the built-in plugin (D-PLUG-8). `resolveWord` does it:

- `serving(word)` for a word of the root project's documents, or a command typed in it;
- `serves(caller, word)` for a call one plugin makes: it resolves in that plugin's own scope;
- `providerIn(ctx, plugin, role, word)` for the running provider of a key such as `verb:port`; the first call starts the
  plugin.

A plugin's own request arrives in `plugin_host_service.go`, which finds the plugin with `serves` and passes the request on.

Code that needs a word's plugin takes a `servingPlugin` from one of these. It never keeps a map of its own.

## Adding to the loader

1. **A new shape, or a rule about one kind, is not code here.** A shape is CUE in the module that owns it, and a rule about one
   kind is that kind's `validate` (D-ROLE-8). The parser and the judge read the composed schema, so they
   need no change for either.
2. **Nothing here names a kind or a verb.** A row is found by the tag its author wrote (D-LOAD-5) in the
   composed schema. The words that do stand here are core's own (D-CORE-2).
3. **Only the declared form is read.** The loader reports any other field with the nearest declared one, and
   the owning kind's `migrate` rewrites it (D-SCH-5).
4. **Every error says where.** It starts with the document and the line; validation joins all it finds.

The tests write a small project with `writeTree`, give it plugins with `schemaBuiltins` or `wordSource`, and
open it. No plugin process runs in them: `running` registers a stand-in provider for one plugin and rev.
