package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// rootCharlyYML is the project document of this repository.
const rootCharlyYML = "../charly.yml"

// TestThePackagingNodeIsWhatDesignAllows: the node `charly-packaging` stands alone in its document and holds its
// description and its packaging, as the contract's #Packaging has it (D-CANDY-11, D-VAL-23). Every format has what
// core needs, the plain package exists, and no plugin is shipped beside the binary (D-PLUG-11).
func TestThePackagingNodeIsWhatDesignAllows(t *testing.T) {
	data, err := os.ReadFile("../packaging/charly.yml")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	ctx := cuecontext.New()
	contract, err := schemacompose.ServedText(ctx, `import "github.com/opencharly/spec/schema"

#Document: close({"charly-packaging"!: close({description!: schema.#Text, packaging!: schema.#Packaging})})
`)
	if err != nil {
		t.Fatal(err)
	}
	node := contract.LookupPath(cue.ParsePath("#Document")).Unify(ctx.Encode(document))
	if err := node.Validate(cue.Concrete(true)); err != nil {
		t.Fatal(err)
	}
	var packaging spec.Packaging
	if err := node.LookupPath(cue.ParsePath(`"charly-packaging".packaging`)).Decode(&packaging); err != nil {
		t.Fatal(err)
	}
	formats := []string{"deb", "pac", "rpm"}
	if got := slices.Sorted(slices.Values(packaging.Format)); !slices.Equal(got, formats) {
		t.Errorf("the packages are built in %v", got)
	}
	if got := slices.Sorted(maps.Keys(packaging.Depend)); !slices.Equal(got, formats) {
		t.Errorf("what core needs is listed for %v", got)
	}
	for format, names := range packaging.Depend {
		if len(names) == 0 {
			t.Errorf("format %s has nothing of what core needs", format)
		}
	}
	if packaging.Name != "charly" || packaging.Variant["charly"] == nil {
		t.Errorf("no variant is the plain package: the name is %q", packaging.Name)
	}
	for name, variant := range packaging.Variant {
		if variant == nil || len(variant.Depend) == 0 || len(variant.Plugin) > 0 {
			t.Errorf("variant %s is empty or ships plugins beside the binary: %+v", name, variant)
		}
	}
}

// TestCharlyDevInstallsTheBinaryOfThisTree: the candy the check deployments compose copies the binary that
// scripts/bootstrap-charly.sh builds, so that they run the code of this tree.
func TestCharlyDevInstallsTheBinaryOfThisTree(t *testing.T) {
	data, err := os.ReadFile(rootCharlyYML)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		CharlyDev struct {
			Candy struct {
				Plan []struct {
					Copy string `yaml:"copy"`
					To   string `yaml:"to"`
				} `yaml:"plan"`
			} `yaml:"candy"`
		} `yaml:"charly-dev"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	for _, step := range document.CharlyDev.Candy.Plan {
		if step.Copy == "bin/charly" && step.To == "/usr/bin/charly" {
			return
		}
	}
	t.Error("no step of charly-dev copies bin/charly to /usr/bin/charly")
}

// releaseWorkflow is the workflow that publishes a release.
const releaseWorkflow = "../.github/workflows/release-binary.yml"

// TestTheReleaseIsTheBinaryAlone: a release publishes the binary of each architecture and the metadata its
// packages are built from, and no plugin file, because the binary carries its built-in plugins (D-CORE-4).
// scripts/check-release.sh has run the binary alone before the upload, and the release is a pre-release.
func TestTheReleaseIsTheBinaryAlone(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				If   string `yaml:"if"`
				Run  string `yaml:"run"`
				Uses string `yaml:"uses"`
				With struct {
					Files      string `yaml:"files"`
					Prerelease bool   `yaml:"prerelease"`
					MakeLatest string `yaml:"make_latest"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	checked, published := false, false
	for _, step := range workflow.Jobs["build"].Steps {
		if strings.TrimSpace(step.Run) == "bash scripts/check-release.sh bin/charly-linux-amd64" && step.If == "env.SKIP != 'true'" {
			checked = true
		}
		if !strings.HasPrefix(step.Uses, "softprops/action-gh-release@") {
			continue
		}
		published = true
		if !checked {
			t.Error("the release is published before its binary is checked")
		}
		if !step.With.Prerelease || step.With.MakeLatest != "false" {
			t.Error("the release becomes the latest one")
		}
		want := []string{"bin/charly-linux-amd64", "bin/charly-linux-arm64", "charly-candy-charly.yml"}
		if got := strings.Fields(step.With.Files); !slices.Equal(got, want) {
			t.Errorf("the release publishes %v, want %v", got, want)
		}
	}
	if !published {
		t.Error("no step publishes the release")
	}
	if stamp := "go version -m bin/charly-linux-arm64"; !strings.Contains(string(data), stamp) {
		t.Errorf("the arm64 binary, which cannot run on the runner, is published without %q", stamp)
	}
}

// TestReleaseWorkflowHasOneReleaseTrigger: the release workflow starts on the tag-on-merge
// completion and on a manual dispatch only. tag-on-merge creates every tag with the org App,
// whose tag push would fire `push: tags` as well, so a `push` trigger would start a second
// build of the same merge, which does not ask whether the tag is released.
func TestReleaseWorkflowHasOneReleaseTrigger(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflow, err)
	}
	var wf struct {
		On map[string]yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("parse %s: %v", releaseWorkflow, err)
	}
	got := slices.Sorted(maps.Keys(wf.On))
	if want := []string{"workflow_dispatch", "workflow_run"}; !slices.Equal(got, want) {
		t.Errorf("release-binary.yml triggers on %v, want %v: one release trigger, the tag-on-merge completion", got, want)
	}
}

// TestOnlyACompleteReleaseIsPublished (D-PLUG-11): one step of the workflow publishes, and only after the step before it
// found no difference between the plugins of the binary and those DESIGN names. That step runs here as it is written,
// with a `go` that answers as the comparison would.
func TestOnlyACompleteReleaseIsPublished(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				If   string `yaml:"if"`
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	comparison, published := "", 0
	for _, job := range wf.Jobs {
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "COMPLETE=") {
				if comparison != "" || published > 0 {
					t.Error("the comparison is not the one step before the release that decides")
				}
				comparison = step.Run
			}
			if strings.Contains(step.Uses, "release") || strings.Contains(step.Run, "gh release create") || strings.Contains(step.Run, "gh release upload") {
				published++
				if step.If != "env.RELEASE_TAG != '' && env.COMPLETE == 'true'" {
					t.Errorf("a release is published if %q", step.If)
				}
			}
		}
	}
	if published != 1 || comparison == "" {
		t.Fatalf("%d steps publish a release, want 1, after the comparison %q", published, comparison)
	}
	for name, c := range map[string]struct {
		answers, decides string
		ends             bool
	}{
		"no difference":          {"exit 0", "COMPLETE=true\n", false},
		"a word is missing":      {"echo missing kind:pod", "", false},
		"it cannot be told":      {"exit 1", "", true},
		"it runs the comparison": {`case "$*" in *./internal/builtinwords*) exit 1;; esac`, "", true},
	} {
		dir := t.TempDir()
		decided := filepath.Join(dir, "decided")
		for file, text := range map[string]string{"bin/go": "#!/bin/sh\n" + c.answers + "\n", "charly/go.mod": "", "decided": ""} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		run := exec.Command("bash", "-e", "-c", comparison)
		run.Dir, run.Env = dir, append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "GITHUB_ENV="+decided)
		out, err := run.CombinedOutput()
		if got, _ := os.ReadFile(decided); string(got) != c.decides || (err != nil) != c.ends {
			t.Errorf("%s: it decided %q, %v: %s", name, got, err, out)
		}
	}
}

// TestReleaseWorkflowBuildsATagOnce pins the one-build-per-tag shape: two runs for one
// tag must not overlap, or the second replaces a published release's assets under the
// consumers that verify them by digest.
func TestReleaseWorkflowBuildsATagOnce(t *testing.T) {
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflow, err)
	}
	var wf struct {
		Jobs map[string]struct {
			Needs       string `yaml:"needs"`
			Concurrency struct {
				Group            string `yaml:"group"`
				CancelInProgress bool   `yaml:"cancel-in-progress"`
			} `yaml:"concurrency"`
			Outputs map[string]string `yaml:"outputs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("parse %s: %v", releaseWorkflow, err)
	}
	if wf.Jobs["tag"].Outputs["tag"] == "" {
		t.Error("no `tag` job outputs the tag the run is for")
	}
	build := wf.Jobs["build"]
	if build.Needs != "tag" || !strings.Contains(build.Concurrency.Group, "needs.tag.outputs.tag") {
		t.Errorf("build needs %q with concurrency group %q — it is not keyed by the run's tag", build.Needs, build.Concurrency.Group)
	}
	if build.Concurrency.CancelInProgress {
		t.Error("build cancels an in-progress release of its tag")
	}
}
