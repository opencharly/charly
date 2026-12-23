package main

// plugin_override_precedence_test.go — the OVERRIDE-PRECEDENCE contract of the plugin-binary
// resolver (charly #587's named follow-up wave, step 3/3): a local CHARLY_REPO_OVERRIDE tree for
// a plugin's REPO outranks a baked provider binary, and core asks that question ONLY through the
// spec.ProjectLoader seam — never by re-parsing the env (import_purity_test.go + R3).
//
// #587's first arm answered the same question by re-parsing CHARLY_REPO_OVERRIDE in core (a
// directory-prefix match) and was withdrawn for exactly that: loaderkit.RepoOverrideDir owns the
// ONE parse. The cases below pin the seam form — the root arrives from
// spec.ProjectLoader.RepoOverrideDir, is keyed by the plugin's REPO (pluginRepoPath, parsed from
// the candy's source ref), outranks the baked search, and a seam ERROR (a malformed or missing
// override target) fails the plugin load loud instead of silently serving other bytes.

import (
	"testing"
)

// TestPluginRepoPath_NamesTheRepoOfAPluginSource: the seam is asked about the plugin's REPO, so
// the derivation from the candy's source: declaration must yield exactly the key an override
// entry matches (spec.ParseRemoteRef — the same parse the remote-image resolve path uses). A
// source that names no remote repo (a ./-relative or absolute path, a bare single-segment name)
// yields "": nothing for an override to match, and the seam is never asked.
//
// The SHORT form (`owner/repo`, with or without a candy sub-path) is included deliberately: a
// bare owner/repo LHS is what the seam's OWN normalization prefixes github.com to, so a candy
// source written that way must name github.com/owner/repo — deriving "" there left the override
// silently unasked and unapplied (the B14(c) divergence caught on #592). `candy/plugin-local`
// (a two-segment RELATIVE dir) normalizes the same way, which is consistent: a user writing
// that exact LHS into CHARLY_REPO_OVERRIDE gets the same `github.com/candy/plugin-local` key, so
// the two sides agree instead of diverging.
func TestPluginRepoPath_NamesTheRepoOfAPluginSource(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"github.com/opencharly/plugin-h4/candy/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"@github.com/opencharly/plugin-h4/candy/plugin-h4:v2026.237.1417", "github.com/opencharly/plugin-h4"},
		{"opencharly/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"@opencharly/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"opencharly/plugin-h4/candy/plugin-h4", "github.com/opencharly/plugin-h4"},
		{"opencharly/plugin-h4/candy/plugin-h4:v2026.237.1417", "github.com/opencharly/plugin-h4"},
		{"candy/plugin-local", "github.com/candy/plugin-local"},
		{"./candy/plugin-local", ""},
		{"../candy/plugin-local", ""},
		{"/abs/candy/plugin-local", ""},
		{"plugin-local", ""},
		{"", ""},
	} {
		if got := pluginRepoPath(tc.source); got != tc.want {
			t.Errorf("pluginRepoPath(%q) = %q, want %q", tc.source, got, tc.want)
		}
	}
}
