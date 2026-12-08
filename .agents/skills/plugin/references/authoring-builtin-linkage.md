## The builtin linkage form

A provider's Go lives in its candy's module; the charly module carries none. `source: builtin` is the linkage form for a candy whose provider is compiled into the binary that
loads it (`compiled_plugins:` generation falls back to it); a new candy declares the external
github-ref `source:` form. Every builtin is such a candy: `examplerunverb` is
`candy/plugin-examplerunverb/`, guarded by `charly/plugin_examplerunverb_relocated_test.go`.

Every builtin today is ONE of the two CANDY forms in `authoring-recipes.md` — a candy COMPILED IN via `compiled_plugins:`
("Authoring a COMPILED-IN plugin candy") or a HOST-COUPLED check-verb KIT candy ("Authoring a
HOST-COUPLED check-verb candy"). Author new builtins as one of those; there is no in-charly-module
builtins subtree to mirror.

