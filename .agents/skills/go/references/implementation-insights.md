## Implementation insights

Design notes for the Go-side architecture that aren't obvious from reading the source cold — consult before making structural changes.

### Kong flag-namespace collision

The flags of `charly` itself and of its own commands (`charly/main.go`) share one namespace: declaring the same flag on both `CLI` (`charly/main.go`) and a subcommand struct panics with `duplicate flag --<name>` at Kong parse time. Drop the subcommand flag and let users pass the top-level form; keep a subcommand flag only when it has no top-level twin. A plugin's command parses its own arguments, so its flags never meet these.

### The YAML node tree keeps comments

Unmarshal-to-value and re-marshal scrambles comments, key order and node styles. Code that edits an authored
document walks `*yaml.Node` trees and marshals the root once at the end.

### A flag of `charly` is read before the project

The commands of a project are part of the grammar, and the project is the one `-C` names. So `earlyOptions`
(`charly/command_line.go`) parses the options of `charly` itself first and stops at the first word of the
command. An option of `charly` therefore stands before the command: `charly -C ~/shop --refresh box validate`.
After it, the same option belongs to the command. `main` then changes to the directory, opens the project
there and parses the whole line.

### A repository is asked for once

`internal/repository` keeps every repository in the content store (D-STORE-3), with an entry for each tag, which
says its rev, and an entry for each rev, which has its files. A branch such as `main` is a tag too (D-REF-11).

- **A plain run** reaches the network only for an entry the store does not have. A `main` that moved on its
  host stays unnoticed, and a repeated run works without a network.
- **`--refresh`** asks again for the rev of every tag the run names, and downloads only what moved. A CalVer tag never moves
  (D-STORE-5), so it is not asked for again.
- **A damaged file in the store.** `--refresh` also checks the stored content of each repository the run names, and
  fetches a damaged one again, that of a CalVer tag too. A plain run does not check the files of a repository. When the
  damaged file is the rev of a tag, the plain run stops with an error that names `--refresh`. A damaged verdict of the
  kinds (`project_verdict.go`) needs no option: the kinds are asked again.
- **Code that stores content and then its entry** holds `store.Writing()` from before the first until after the second,
  as `resolve` does. Otherwise a sweep of the store can take the content in between.
- **A host that is asked and does not answer** is an error, with and without `--refresh`.
- **Never write into the directory of a repository,** the one a document is read from and a plugin is built
  from. Its files are hard links into the store, so a write would change the stored file, and they are read-only.
  When the directory is gone, charly makes it again from the store.
- **Code that needs several repositories** calls `repoSource.prepare` (`host_closure_row.go`) with all of them
  first, which gets them at the same time.

### A command is found without loading the project

`openProject` stops after Register, so `charly --help`, a mistyped command and `charly version` cost no parse
and no plugin. Code on that path must not call `loadThis`.
