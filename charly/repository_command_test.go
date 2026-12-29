package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
)

// TestACommandNeedsAHostOnlyOnce runs charly itself on a project that imports a repository at `main`. A
// directory stands in for github.com. Once the repository is fetched, the command works without that directory,
// wherever the cache is kept (D-STORE-1, D-STORE-5).
func TestACommandNeedsAHostOnlyOnce(t *testing.T) {
	t.Parallel()
	bin := buildCharlyBinary(t)
	for name, c := range map[string]struct {
		env          func(dir string) []string
		store, files string
	}{
		"the default":      {func(dir string) []string { return []string{"XDG_CACHE_HOME=" + dir} }, "charly/store", "charly/repos"},
		"CHARLY_CACHE_DIR": {func(dir string) []string { return []string{"CHARLY_CACHE_DIR=" + dir + "/c"} }, "c/store", "c/repos"},
		"CHARLY_REPO_CACHE": {func(dir string) []string {
			return []string{"CHARLY_CACHE_DIR=" + dir + "/c", "CHARLY_REPO_CACHE=" + dir + "/files"}
		}, "c/store", "files"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Cleanup(func() { _ = storekit.RemoveView(dir) }) // nobody can write into a view, so its removal needs this
			host := writeTree(t, map[string]string{"opencharly/fixture.git/charly.yml": "repo: opencharly/fixture\n"})
			for _, args := range [][]string{
				{"init", "--quiet", "--initial-branch=main"}, {"add", "."},
				{"-c", "user.name=f", "-c", "user.email=f@example.org", "commit", "--quiet", "--message=f"},
			} {
				cmd := exec.Command("git", args...)
				cmd.Dir = filepath.Join(host, "opencharly/fixture.git")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
			}
			app := writeTree(t, map[string]string{"charly.yml": "repo: opencharly/app\nimport: {fixture: '@github.com/opencharly/fixture:main'}\n"})
			validate := func(options ...string) (string, error) {
				cmd := exec.Command(bin, append(append([]string{"-C", app}, options...), "box", "validate")...)
				cmd.Env = append(os.Environ(), "CHARLY_CACHE_DIR=", "CHARLY_CACHE_HOME=", "CHARLY_REPO_CACHE=", "CHARLY_REPO_OVERRIDE=",
					"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url.file://"+host+"/.insteadof", "GIT_CONFIG_VALUE_0=https://github.com/")
				cmd.Env = append(cmd.Env, c.env(dir)...)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			unanswered := func(options ...string) {
				t.Helper()
				if out, err := validate(options...); err == nil || !strings.Contains(out, "github.com/opencharly/fixture:main: git ls-remote:") {
					t.Errorf("a host that is asked and gone: %v: %s; want an error that names the repository", err, out)
				}
			}

			if err := os.Rename(host, host+"-gone"); err != nil {
				t.Fatal(err)
			}
			unanswered() // nothing is stored yet
			if err := os.Rename(host+"-gone", host); err != nil {
				t.Fatal(err)
			}
			if out, err := validate(); err != nil {
				t.Fatalf("the first run: %v: %s", err, out)
			}
			if err := os.Rename(host, host+"-gone"); err != nil {
				t.Fatal(err)
			}
			if out, err := validate(); err != nil {
				t.Errorf("a repeated run without the host: %v: %s", err, out)
			}
			unanswered("--refresh")

			if _, err := os.Stat(filepath.Join(dir, c.store, "index.json")); err != nil {
				t.Error(err)
			}
			if found, err := filepath.Glob(filepath.Join(dir, c.files, "*/fixture/charly.yml")); err != nil || len(found) != 1 {
				t.Errorf("the files of the repository stand at %v, %v; want one place below %s", found, err, c.files)
			}
		})
	}
}
