package main

// Generic corpus validation for every kind: for each node-form charly.yml,
// iterate its top-level `<name>: {<kind>: …}` nodes and validate each entity
// against #NodeDoc's per-entity grammar. Proves the registered schemas accept the
// whole real corpus.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// parseCorpusDocs decodes a corpus file's YAML multi-document stream and runs
// each document through the SAME parse the loader uses (activeLoaderParser.ParseDoc) — which desugars
// every plan step's `<word>: <input>` plugin sugar IN PLACE, so the CUE value
// gates below see the internal plugin/plugin_input form exactly as the loader's
// validate-before-execute gate does.
func parseCorpusDocs(t *testing.T, f string, data []byte) []spec.ParsedNode {
	t.Helper()
	var all []spec.ParsedNode
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Errorf("%s: yaml: %v", f, err)
			break
		}
		all = append(all, parsedNodesFromDoc(t, &doc)...)
	}
	return all
}

// boxSubmoduleCheckedOut reports whether the box/<distro> submodule rooted at
// boxDir is checked out in THIS worktree. An un-inited git submodule leaves an
// EMPTY gitlink placeholder directory, so os.Stat(boxDir) is a false-positive
// "present"; the submodule's top-level charly.yml manifest is the reliable
// "checked out" signal. The box-corpus tests use it to skip GRACEFULLY (rather
// than hard-fail) on a box-less checkout, so `go test ./...` is green when box/*
// is not inited while still validating the corpus when it is.
func boxSubmoduleCheckedOut(boxDir string) bool {
	_, err := os.Stat(filepath.Join(boxDir, "charly.yml"))
	return err == nil
}

// TestCueBox_Corpus validates every discovered box entity (node-form
// box/<distro>/box/<name>/charly.yml) against #Box.
func TestCueBox_Corpus(t *testing.T) {
	matches, err := filepath.Glob("../box/*/box/*/charly.yml")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(matches) == 0 {
		// Distinguish "box submodules not checked out" (genuinely absent → skip so
		// the suite stays green on a box-less checkout) from "box present but the
		// discovery glob is wrong" (a real regression → fall through to the ok==0
		// t.Fatal below). A checked-out box submodule always has its top-level
		// box/<distro>/charly.yml manifest; an un-inited one leaves only an empty
		// gitlink placeholder dir.
		distroDirs, _ := filepath.Glob("../box/*")
		anyCheckedOut := false
		for _, d := range distroDirs {
			if boxSubmoduleCheckedOut(d) {
				anyCheckedOut = true
				break
			}
		}
		if !anyCheckedOut {
			t.Skip("no box/* submodule checked out — no box corpus to validate")
		}
	}
	var ok int
	for _, f := range matches {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		// Unified node-form: `box:` is not a kind. A discovered
		// box/<distro>/box/<name>/charly.yml entity is a
		// `<name>: {candy: {base|from: …}}` IMAGE — parse (which
		// desugars the inline plan) and validate each node's `candy` discriminator
		// value against #Box (still the image def; `box`→#Box is registered as an
		// internal validation key). A candy carrying neither base: nor from: is a
		// LAYER fragment, not an image, so it is not validated here.
		for _, pn := range parseCorpusDocs(t, f, data) {
			if pn.Disc != "candy" {
				continue
			}
			// The parsed-node box⊻layer routing (parser consolidation F2.1): the base/from
			// marker scan reads the canonical JSON body — the deleted genericNode discValue
			// walk is gone.
			var body map[string]json.RawMessage
			if len(pn.Body) == 0 || json.Unmarshal([]byte(pn.Body), &body) != nil {
				continue
			}
			if _, hasBase := body["base"]; !hasBase {
				if _, hasFrom := body["from"]; !hasFrom {
					continue // a layer fragment, not an image — validated as #Candy elsewhere
				}
			}
			candy, cerr := requireProjectLoader().CueDocFromJSON(f, pn.Body)
			if cerr != nil {
				t.Errorf("%s: ingest %q: %v", f, pn.Name, cerr)
				continue
			}
			if verr := requireProjectLoader().ValidateEntityClosedCUE("box", f, candy); verr != nil {
				t.Errorf("FAIL %s", verr)
				continue
			}
			ok++
		}
	}
	t.Logf("box CUE validation: %d/%d discovered box entities validated", ok, len(matches))
	if ok == 0 {
		t.Fatal("no box entities validated (glob/path wrong?)")
	}
}

func nodeFormCorpusFiles() []string {
	// ../charly.yml is the repo's own project manifest, still authored in the pre-cutover
	// shape; its corpus validation lives with the manifest cutover.
	return []string{
		"../box/arch/charly.yml", // box submodule stacks
		"../box/fedora/charly.yml",
		"../box/debian/charly.yml",
		"../box/ubuntu/charly.yml",
		"../box/cachyos/charly.yml",
		"charly.yml", // the binary-embedded default (distro/builder/init/resource/sidecar vocabulary), relative to charly/
	}
}

func TestCueKinds_Corpus(t *testing.T) {
	// Unified node-form discovery: a top-level `<name>: {<kind>: …}` node IS an
	// entity of <kind> (the legacy kind-keyed `<kind>: {<name>: …}` map is rejected
	// at load — node-form is the only authoring surface). Each
	// entity node is validated through #NodeDoc's per-entity pattern constraint
	// (`{[!~dir]: #Node}`) via FillPath — the SAME non-concrete, closedness-only
	// gate the loader seam's ValidateNodeDocCUE (validate-before-execute) uses, so the
	// per-kind #<Kind> def types each kind-value while the vm `source` disjunction
	// stays lazy (no spurious concrete "incomplete value" artifact).
	// C2-candy: every authoring kind is externalized — #Node is an OPEN struct with NO arms, so
	// KindWords is EMPTY and the #NodeDoc per-entity grammar is structural-only (validating a node
	// against it is now vacuous). The corpus VALUE gate moved to the per-kind value defs the
	// PROVIDER declares (kindValueDefPath: candy → #CandyValue, pod/vm/kubernetes/local/
	// kindcluster/kubevirt → #<Kind>Value, falling back to spec.KindValueDefs while a body still
	// lives in the base) — the SAME host-side gate the loader runs (validateKindValueCUE). So this
	// corpus test validates each node's inline discriminator value against its declared value def
	// (non-concrete closedness), proving the whole real corpus passes the host-side gate. Plugin
	// kinds that declare a self-contained input def instead (agent/init/distro/…) are validated by
	// their served plugin schema at runPluginKind and skipped here.
	kinds := make([]string, 0, len(spec.KindValueDefs))
	for k := range spec.KindValueDefs {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)

	counts := map[string]int{}
	parsedTotal := 0
	for _, f := range nodeFormCorpusFiles() {
		data, err := os.ReadFile(f)
		if err != nil {
			continue // layout may omit a file
		}
		// Register external deploy substrate words declared by this file's
		// discovered candies, so a deploy/bed using such a word (e.g. an
		// exampledeploy deploy) parses as an entity below — it
		// is validated via the loader/bed path, not the kept core value defs this
		// test covers (the same exemption plugin KIND nodes get).
		prescanDeclaredPluginWords(data, filepath.Dir(f))
		nodes := parseCorpusDocs(t, f, data)
		parsedTotal += len(nodes)
		for _, gn := range nodes {
			if isPreMigrationCandy(f, gn.Disc, gn.Name) {
				// The declared one-entry transition exclusion (pre_migration_corpus_test.go):
				// this candy still authors the `volume:` list shape, which the current #CandyValue
				// schema rejects; it is removed by the change that re-pins box/fedora after
				// opencharly/distro-fedora#163 lands.
				// Every other candy in this file is still parsed and validated below.
				t.Logf("pre-migration exclusion %s:%s.%s — opencharly/distro-fedora#163", f, gn.Disc, gn.Name)
				continue
			}
			prov, _ := providerRegistry.ResolveKind(gn.Disc)
			if _, gated := kindValueDefPath(prov, gn.Disc); !gated {
				// A PLUGIN kind declaring a self-contained input def (agent/distro/init/…)
				// or an external deploy substrate — validated by the plugin's served schema
				// at runPluginKind / the loader path, not by a kind value def, so skip it
				// here (the loader parse already hard-rejected any node with NO recognized
				// discriminator).
				continue
			}
			// Validate the node's (desugared) inline discriminator value against the value
			// def its provider declares (#CandyValue / #<Kind>Value) — the SAME host-side
			// closedness gate the loader runs (validateKindValueCUE) over the real corpus.
			if verr := validateKindValueCUE(gn, prov); verr != nil {
				t.Errorf("FAIL %s:%s.%s: %v", f, gn.Disc, gn.Name, verr)
				continue
			}
			counts[gn.Disc]++
		}
	}
	for _, kind := range kinds {
		t.Logf("kind %-9s: %d real entities validated", kind, counts[kind])
	}
	if parsedTotal == 0 {
		t.Fatal("no corpus nodes parsed (node-form discovery wrong?)")
	}
}
