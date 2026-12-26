package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestADirectoryIsTheOneBeforeTheCommand (D-PROTO-16): `-C` is an option of charly for every command, and
// the same letters after the command are the command's own.
func TestADirectoryIsTheOneBeforeTheCommand(t *testing.T) {
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	t.Setenv("CHARLY_PROJECT_DIR", other)
	for line, want := range map[string]string{
		"box validate":                    here,
		"-C " + other + " box validate":   other,
		"--dir=" + other + " box":         other,
		"-C sub box":                      filepath.Join(here, "sub"),
		"--host o -C " + other + " box":   other,
		"-C " + other + " --help":         other,
		"cmd web tool -C " + other:        here,
		"cmd web -- tool --dir " + other:  here,
		"--host o cmd web tool -C /other": here,
		"-C":                              here,
	} {
		if got, refresh, err := earlyOptions(strings.Fields(line)); err != nil || got != want || refresh {
			t.Errorf("charly %s runs in %s, refresh %t, %v; want %s", line, got, refresh, err, want)
		}
	}
	for line, want := range map[string]bool{
		"--refresh box validate":                true,
		"-C " + other + " --refresh box":        true,
		"--refresh":                             true,
		"cmd web -- tool --refresh":             false,
		"cmd web tool --refresh --refresh=true": false,
	} {
		if _, got, err := earlyOptions(strings.Fields(line)); err != nil || got != want {
			t.Errorf("charly %s asks again: %t, %v; want %t", line, got, err, want)
		}
	}
}

// TestARootIsTheNearestDocumentWithARepo: the directory of a candy, whose document names no repository, is in
// the project above it.
func TestARootIsTheNearestDocumentWithARepo(t *testing.T) {
	top := writeTree(t, map[string]string{
		"p/charly.yml":           "repo: o/p\ndiscover: [candy]\n",
		"p/candy/web/charly.yml": "web: {description: d}\n",
		"p/candy/web/deep/x":     "",
		"p/lib/charly.yml":       "repo: o/lib\n",
		"none/charly.yml":        "web: {description: d}\n",
		"broken/charly.yml":      "repo: [\n",
		"p/wrong/charly.yml":     "repo: [o/wrong]\n", // a `repo:` with a wrong value is one (D-LOAD-7)
		"p/empty/charly.yml":     "repo:\n",
	})
	for dir, want := range map[string]string{
		"p": "p", "p/candy/web": "p", "p/candy/web/deep": "p", "p/lib": "p/lib", "p/wrong": "p/wrong", "p/empty": "p/empty", "none": "",
	} {
		if want != "" {
			want = filepath.Join(top, want)
		}
		if got, err := projectRoot(filepath.Join(top, dir)); err != nil || got != want {
			t.Errorf("the root of %s is %q, %v; want %q", dir, got, err, want)
		}
	}
	if got, err := projectRoot(filepath.Join(top, "broken")); err == nil || !strings.Contains(err.Error(), filepath.Join("broken", "charly.yml")) {
		t.Errorf("a document that is no YAML: %q, %v", got, err)
	}
}
