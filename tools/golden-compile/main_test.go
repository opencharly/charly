package main

// main_test.go — the loader's regression: a fixture document may carry a top-level
// non-entity key, and the loader must decode the entity it was asked for regardless.

import (
	"testing"

	"gopkg.in/yaml.v3"
)

const fixtureWithTopLevelList = `import:
    - arch: '@github.com/opencharly/distro-arch:v2026.336.2208'

demo:
    candy:
        description: a minimal candy
`

func TestDecodeEntityToleratesATopLevelListKey(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(fixtureWithTopLevelList), &doc); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	ly, err := decodeEntity(&doc, "demo", "charly.yml")
	if err != nil {
		t.Fatalf("decodeEntity with a top-level `import:` list: %v", err)
	}
	if ly.Description == "" {
		t.Fatal("decodeEntity returned an empty candy")
	}
}

func TestDecodeEntityNamesAMissingEntity(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(fixtureWithTopLevelList), &doc); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if _, err := decodeEntity(&doc, "absent", "charly.yml"); err == nil {
		t.Fatal("decodeEntity accepted an entity that is not in the document")
	}
}
