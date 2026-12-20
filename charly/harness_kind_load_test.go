package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestSkillKind_AuthoredNodeLoad follows the signed skill-node contract:
// a skill next to its owning candy retains its explicit path and owner.
func TestSkillKind_AuthoredNodeLoad(t *testing.T) {
	const document = `postgresql:
    description: Postgres 16 + contrib.
postgresql-skill:
    skill:
        description: Use when working with PostgreSQL.
        location: docs/postgres/SKILL.md
        family: infrastructure
        owner: postgresql
`
	for _, tc := range []struct {
		name, doc, rejected string
	}{
		{name: "explicit skill node", doc: document},
		{name: "retired candy field", doc: strings.Replace(document, "postgresql-skill:", "    skills: [.agents/skills]\npostgresql-skill:", 1), rejected: "skills"},
		{name: "missing node location", doc: strings.ReplaceAll(document, "        location: docs/postgres/SKILL.md\n", ""), rejected: "location"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(snapshotProviderState())
			dir := t.TempDir()
			at := filepath.Join(dir, "docs/postgres")
			if err := os.MkdirAll(at, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(at, "SKILL.md"), []byte("---\nname: postgres\ndescription: PostgreSQL\n---\nSkill body.\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(tc.doc), 0644); err != nil {
				t.Fatal(err)
			}
			uf, _, err := LoadUnified(dir)
			if tc.rejected != "" {
				if err == nil || !strings.Contains(err.Error(), tc.rejected) {
					t.Fatalf("want rejection naming %s, got %v", tc.rejected, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var skill map[string]any
			raw := uf.PluginKinds["skill"]["postgresql-skill"]
			if err := json.Unmarshal(raw, &skill); err != nil {
				t.Fatalf("decode loaded skill: %v, payload %s", err, raw)
			}
			if skill["location"] != "docs/postgres/SKILL.md" || skill["owner"] != "postgresql" {
				t.Fatalf("location or owner was lost: %s", raw)
			}
		})
	}
}

// TestDocKind_CompiledInStackedNodes proves the `doc` kind — the 4th harness-surface corpus
// kind — is admitted exactly like skill/hook/marketplace (R3, no special-casing): a `doc:`
// entity whose serving plugin (candy/plugin-harness-kind, the SAME compiled-in unit) is
// recognized at parse (the init() registration feeds the Threaded.Kinds snapshot →
// loaderkit.classifyKind admits `doc` top-level), validated at load against the served
// #DocInput schema (validateAuthoredPluginInput), and decoded by runPluginKind into
// uf.PluginKinds["doc"]. A SINGLE charly.yml stacks a `candy:` node and a sibling `doc:`
// node (ParseDoc iterates every top-level node, each with its own single discriminator).
func TestDocKind_CompiledInStackedNodes(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	dir := t.TempDir()
	// The doc body mirrors the repo's TOP-LEVEL project charly.yml docs node (the
	// #Doc contract exercised by the spec round-trip tests).
	rootYAML := `discover:
    - path: candy
      recursive: true
docs:
    doc:
        description: The generated half of the documentation site.
        projection: [recipe, cli, registry, candy, box, plugin, landing]
        hand_authored: [start, concepts, guides]
`
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(rootYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	uf, _, err := LoadUnified(dir)
	if err != nil {
		t.Fatalf("LoadUnified must parse a doc node: %v", err)
	}
	byName, ok := uf.PluginKinds["doc"]
	if !ok {
		t.Fatalf("no uf.PluginKinds[doc] (the doc kind did not decode); have kinds %v", pluginKindKeys(uf))
	}
	got, ok := byName["docs"]
	if !ok {
		t.Fatalf("doc entity not decoded; have %v", byName)
	}
	body := string(got)
	for _, want := range []string{"description", "hand_authored", "start", "concepts", "guides"} {
		if !strings.Contains(body, want) {
			t.Fatalf("decoded doc body missing %q:\n%s", want, body)
		}
	}
}

// TestDocKind_RejectsInvalidBody proves the served-schema load gate mirrors
// skill/hook/marketplace: a doc body violating #DocInput (here: an unknown top-level
// field against the closed def) is rejected at load, not silently accepted.
func TestDocKind_RejectsInvalidBody(t *testing.T) {
	t.Cleanup(snapshotProviderState())
	dir := t.TempDir()
	rootYAML := `discover:
    - path: candy
      recursive: true
docs:
    doc:
        description: The generated half of the documentation site.
        bogus_field: true
`
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(rootYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := LoadUnified(dir)
	if err == nil {
		t.Fatal("LoadUnified must FAIL when a doc body violates #DocInput (unknown field)")
	}
	if !strings.Contains(err.Error(), "doc") {
		t.Fatalf("error %q must name the failing doc entity", err)
	}
}
