# source-maps — auditing skill source maps against the code

Many skills name Go code: `Source:` frontmatter, file tables (`| charly/foo.go | … |`) and
inline type or function names. A refactor that renames a file or a symbol leaves those
claims false, and nothing fails. Audit them as one sweep:

1. **Extract the claims** — every `charly/*.go` file name and every identifier the skills
   cite — and check each against the source: does the file exist, is the symbol still
   defined (`gopls` or `grep -rn`)? Search inside each repo's own checkout: an umbrella
   `git grep` does not cross a gitlink, so it reports a false zero.
2. **Drop the false positives** before flagging: URL substrings (`pkg.go.dev`), substring
   artifacts (`mcp.go` inside `p.go`), files of another project, and a skill that names a
   file as the thing to avoid.
3. **Never assert where alias residue lives.** A `charly/*_aliases.go` line is residue the
   zero-alias work deletes; state the owning plugin or SDK package instead.
4. **Fix every copy** of a false claim in one claim-keyed sweep (`/charly-internals:evidence`),
   at each skill's source repo, and land it as documentation (`/charly-internals:guidance`).
