package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTerminalAgentCandiesExposeGeneratedProfiles asserts the claude-code/codex terminal
// profile and agent_provide wiring survives parsing in the node form the standalone layer
// repositories publish: each manifest is parsed with the same parseCandyYAML seam the scan uses.
func TestTerminalAgentCandiesExposeGeneratedProfiles(t *testing.T) {
	for _, name := range []string{"claude-code", "codex"} {
		dir := t.TempDir()
		manifest := filepath.Join(dir, "charly.yml")
		body := name + `:
  description: Terminal agent candy.
  agent_provide:
    - provider: tmux
      protocol_version: 2
      profiles: [` + name + `]
      interaction_modes: [terminal]
      persistence: required
      semantic_completion: true
  terminal_profile:
    ` + name + `:
      name: ` + name + `
      entrypoint: [` + name + `]
      cols: 120
      rows: 40
      semantic_adapter: ` + name + `
      keys: [enter, escape, tab, ctrl-c]
      persistence: required
      transcript: both
`
		if err := os.WriteFile(manifest, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		candy, _, err := parseCandyYAML(manifest)
		if err != nil {
			t.Fatalf("%s: parse %s: %v", name, manifest, err)
		}
		profile, ok := candy.TerminalProfiles[name]
		if !ok {
			t.Fatalf("%s: terminal profile missing", name)
		}
		if profile.Name != name || len(profile.Entrypoint) == 0 || profile.Persistence != "required" || profile.Transcript != "both" {
			t.Errorf("%s: incomplete profile: %#v", name, profile)
		}
		if len(candy.AgentProvide) != 1 || len(candy.AgentProvide[0].Profiles) != 1 || candy.AgentProvide[0].Profiles[0] != name {
			t.Errorf("%s: agent_provide does not reference profile", name)
		}
	}
}
