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
  (D-STORE-5), so it is not asked for again, unless what the store has of it is damaged.
- **A damaged file in the store** is repaired like this, for a CalVer tag as for any other:
  - *The rev of a tag,* or the files that describe the entry of a tag or of a rev: a plain run stops with an error that
    names `--refresh`. `charly --refresh …` asks the host again and stores the entry again, also for a CalVer tag.
  - *A file of a repository:* a plain run does not check the content of these files, so it uses a damaged one. When a
    file is lost, it stops with an error that names `--refresh`. `--refresh` checks all files of the repositories the
    run names, and fetches a repository with a damaged or lost file again.
  - *What the kinds said about a load* (`project_verdict.go`): the user does nothing and is told nothing. The next load
    asks the kinds again, so every error and warning is there, and stores their answer again.
  - *A plugin program that charly built:* the next call builds it again.
  - *`index.json` of the store,* which names all entries: every run that reads a project stops, also with `--refresh`,
    and the error names the path of the file. Move the directory `store` that it is in out of the cache, by default
    `~/.cache/charly/store`. The next run fetches the repositories again and builds the plugins again. Do not delete the
    old directory before you know what else is in it: images that charly stored are there too, and nothing fetches them
    again.
  - *Anything else that is wrong,* such as a file that charly may not read: every run that needs the file stops with
    what the system says, also with `--refresh`. Put that right by hand.
- **Code that stores content and then its entry** calls `written, err := store.Writing()` before it stores the
  content, and `written()` after it has stored the entry, or when storing failed (a `defer`). `resolve` in
  `internal/repository/repository.go` is an example. Otherwise a sweep, which removes what no entry names, can take the
  content in between.
- **A host that is asked and does not answer** is an error, with and without `--refresh`.
- **Never write into the directory of a repository,** the one a document is read from and a plugin is built
  from. Its files are hard links into the store, so a write would change the stored file, and they are read-only.
  When the directory is gone, charly makes it again from the store.
  Its directories are read-only too, so `rm -rf` of the whole cache first needs `chmod -R u+w`.
- **Code that needs several repositories** calls `repoSource.prepare` (`host_closure_row.go`) with all of them
  first, which gets them at the same time.

### A command is found without loading the project

`openProject` stops after Register, so `charly --help`, a mistyped command and `charly version` cost no parse
and no plugin. Code on that path must not call `loadThis`.
