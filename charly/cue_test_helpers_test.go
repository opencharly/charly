package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// decodeViaCUEForTest decodes a YAML body into out (a pointer) through the CUE
// loader's normalize+decode path. Tests that decode a shorthand body route through
// here so they exercise the actual loader behavior (normalizer expanders + CUE Decode).
func decodeViaCUEForTest(t *testing.T, body string, out any) error {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		return err
	}
	node := &doc
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		node = node.Content[0]
	}
	return requireProjectLoader().DecodeEntityViaCUE(node, reflect.TypeOf(out).Elem(), out, "test")
}

// candyBodyGuardErr runs the candy-manifest load-time guards (legacy-key + unknown-top-level-key
// typo detection) against a bare candy body, by driving the REAL production path: it writes the body
// into a kind-keyed manifest and calls parseCandyYAML, exactly as a scan does.
//
// The two guard functions are unexported inside sdk/loaderkit's parse mechanism, so this helper
// exercises them through the seam the product uses — proving the guards are reached by a real
// parse, not merely that the functions exist.
func candyBodyGuardErr(body string) error {
	var indented strings.Builder
	for _, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		indented.WriteString("  " + line + "\n")
	}
	tmp, err := os.MkdirTemp("", "candyguard")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	path := filepath.Join(tmp, spec.UnifiedFileName)
	doc := "testcandy:\n  description: fixture\n" + indented.String()
	if werr := os.WriteFile(path, []byte(doc), 0o644); werr != nil {
		return werr
	}
	_, _, perr := parseCandyYAML(path)
	return perr
}
