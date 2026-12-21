package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemPluginRoots(t *testing.T) {
	for _, c := range []struct {
		name, content, want, err string
		writeEmpty               bool
	}{
		{name: "absent"},
		{name: "present zero-byte file", writeEmpty: true},
		{name: "no plugin directive", content: "import: {}\n"},
		{name: "empty directive", content: "plugin: {}\n"},
		{name: "ordinary ref", content: "plugin:\n  box: {repo: opencharly/plugin-box, release: v2026.276.1100}\n", want: "v2026.276.1100"},
		{name: "missing release", content: "plugin:\n  box: {repo: opencharly/plugin-box}\n", err: "release"},
		{name: "wrong word", content: "plugin:\n  box: {repo: opencharly/plugin-check, release: v2026.276.1100}\n", err: "repo"},
		{name: "string shorthand", content: "plugin: {box: box}\n", err: "box"},
		{name: "unreadable as file", err: "directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "charly.yml")
			t.Setenv(systemConfigEnv, path)
			if c.name == "unreadable as file" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if c.writeEmpty || c.content != "" {
				if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			roots, err := systemPluginRoots()
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) || !strings.Contains(err.Error(), path) {
					t.Fatalf("want %q at the system path, got %v", c.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := string(roots["box"].Release); got != c.want {
				t.Fatalf("box release = %q; want %q", got, c.want)
			}
			if c.want == "" && (roots == nil || len(roots) != 0) {
				t.Fatalf("want an empty map, got %#v", roots)
			}
		})
	}
}

// generatedSystemList is the system plugin list the charly release build writes: a generated header
// comment and a top-level `plugin:` map keyed by word, each entry `{repo: opencharly/plugin-<word>,
// release: vYYYY.DDD.HHMM}` with the time of day written with four digits.
const generatedSystemList = "testdata/charly-system.yml"

// TestSystemPluginRootsReadsTheListTheReleaseWrites pins the seam between the generator and the
// reader: the reader accepts exactly the file the release build renders, header comment and flow-form
// rows included, and each entry keeps the release the generator wrote.
func TestSystemPluginRootsReadsTheListTheReleaseWrites(t *testing.T) {
	path, err := filepath.Abs(generatedSystemList)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemConfigEnv, path)
	roots, err := systemPluginRoots()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 12 {
		t.Fatalf("the generated list has 12 entries, the reader returned %d: %v", len(roots), roots)
	}
	for word, ref := range roots {
		if want := "opencharly/plugin-" + word; string(ref.Repo) != want {
			t.Errorf("%s: repo = %q, want %q", word, ref.Repo, want)
		}
	}
	// A release cut before 10:00 keeps its leading zero: the repository tag pairs `v2026.351.0103`
	// with the module version `v0.2026351.103`, and the entry names the tag.
	if got := string(roots["harness-kind"].Release); got != "v2026.351.0103" {
		t.Errorf("harness-kind release = %q, want v2026.351.0103", got)
	}
	if got := string(roots["box"].Release); got != "v2026.353.0953" {
		t.Errorf("box release = %q, want v2026.353.0953", got)
	}
}

// TestSystemPluginRootsRefusesATimeOfDayWithoutItsLeadingZero: a release written the way a module
// version is (three digits, `v2026.351.103`) is not a repository tag, and the reader refuses it
// naming the file.
func TestSystemPluginRootsRefusesATimeOfDayWithoutItsLeadingZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly-system.yml")
	if err := os.WriteFile(path, []byte("plugin:\n    harness-kind: {repo: opencharly/plugin-harness-kind, release: v2026.351.103}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemConfigEnv, path)
	_, err := systemPluginRoots()
	if err == nil || !strings.Contains(err.Error(), "release") || !strings.Contains(err.Error(), path) {
		t.Fatalf("a three-digit time of day must be refused naming the release and %s, got: %v", path, err)
	}
}
