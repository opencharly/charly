package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// stubRemoteRepos makes fetchRemoteRepo resolve each "<repo-path>@<version>" key to a fixture
// directory holding the given files, so a remote reference is read without a network.
func stubRemoteRepos(t *testing.T, repos map[string]map[string]string) {
	t.Helper()
	dirs := map[string]string{}
	for key, files := range repos {
		dir := t.TempDir()
		for rel, body := range files {
			writeFixture(t, dir, rel, body)
		}
		dirs[key] = dir
	}
	orig := fetchRemoteRepo
	t.Cleanup(func() { fetchRemoteRepo = orig })
	fetchRemoteRepo = func(repoPath, version string) (string, error) {
		if dir, ok := dirs[repoPath+"@"+version]; ok {
			return dir, nil
		}
		return "", errors.New("no such fixture repository")
	}
}

// remoteCandy is a manifest holding one candy whose `default:` sets update_gate.
func remoteCandy(name, gate string) string {
	return name + ":\n  description: remote " + name + "\n  step:\n    - check: echo " + name +
		"\n      command: \"true\"\n  default:\n    update_gate: " + gate + "\n"
}

// TestLinkNodeDefaults_RemotelyComposedCandyDefault proves a candy a box composes by a remote
// reference contributes its `default:` to the deployment (DESIGN §14.5, D-DEF-3).
func TestLinkNodeDefaults_RemotelyComposedCandyDefault(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{
		"github.com/opencharly/layer-tool@v2026.1.1": {filepath.Join("candy", "tool", "charly.yml"): remoteCandy("tool", gateRestart)},
	})
	uf := loadDefaultsFixture(t, `basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/layer-tool/candy/tool:v2026.1.1']
mypod:
  pod:
    from: basebox
`)
	if got := uf.Deploy["mypod"].UpdateGate; got != gateRestart {
		t.Fatalf("UpdateGate = %q, want the remote candy's default %q", got, gateRestart)
	}
}

// TestLinkNodeDefaults_RepoRootRemoteCandy proves a candy at a repository's root, keyed by its own
// name rather than the repository's, is found as the manifest's one candy body, beside a top-level
// `repo:` directive that is not a node.
func TestLinkNodeDefaults_RepoRootRemoteCandy(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{
		"github.com/opencharly/layer-svc@v2026.1.1": {"charly.yml": "repo: github.com/opencharly/layer-svc\n\n" + remoteCandy("svc", gateFull)},
	})
	uf := loadDefaultsFixture(t, `basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/layer-svc:v2026.1.1']
mypod:
  pod:
    from: basebox
`)
	if got := uf.Deploy["mypod"].UpdateGate; got != gateFull {
		t.Fatalf("UpdateGate = %q, want the repo-root candy's default %q", got, gateFull)
	}
}

// TestLinkNodeDefaults_SameLastSegmentRemoteCandies proves two remote candies whose references end
// in the same segment are distinct steps: the later one is nearer and wins.
func TestLinkNodeDefaults_SameLastSegmentRemoteCandies(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{
		"github.com/opencharly/layer-a@v2026.1.1": {filepath.Join("candy", "tool", "charly.yml"): remoteCandy("tool", gateFull)},
		"github.com/opencharly/layer-b@v2026.1.1": {filepath.Join("candy", "tool", "charly.yml"): remoteCandy("tool", gateRestart)},
	})
	uf := loadDefaultsFixture(t, `basebox:
  description: basebox
  from: fedora-src
  require:
    - '@github.com/opencharly/layer-a/candy/tool:v2026.1.1'
    - '@github.com/opencharly/layer-b/candy/tool:v2026.1.1'
mypod:
  pod:
    from: basebox
`)
	if got := uf.Deploy["mypod"].UpdateGate; got != gateRestart {
		t.Fatalf("UpdateGate = %q, want the later candy's default %q", got, gateRestart)
	}
}

// TestLinkNodeDefaults_UnfetchableRemoteCandyFails proves a remote candy the fetch cannot reach
// fails the load naming the reference, rather than dropping its step.
func TestLinkNodeDefaults_UnfetchableRemoteCandyFails(t *testing.T) {
	stubRemoteRepos(t, nil)
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", fedoraSourceNodes+`basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/layer-gone/candy/gone:v2026.1.1']
mypod:
  pod:
    from: basebox
`)
	absentLocalDocument(t)
	_, _, err := LoadUnified(root)
	if err == nil || !strings.Contains(err.Error(), "@github.com/opencharly/layer-gone/candy/gone:v2026.1.1") {
		t.Fatalf("LoadUnified err = %v, want a failure naming the unfetchable reference", err)
	}
}

// TestLinkNodeDefaults_RootManifestWithSeveralCandies proves a root manifest declaring several
// candies contributes the candy the manifest parser chooses — its first candy node — as the scan
// does, rather than failing or picking another.
func TestLinkNodeDefaults_RootManifestWithSeveralCandies(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{
		"github.com/opencharly/pod-multi@v2026.1.1": {"charly.yml": remoteCandy("first", gateRestart) + remoteCandy("second", gateFull)},
	})
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", fedoraSourceNodes+`basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/pod-multi:v2026.1.1']
mypod:
  pod:
    from: basebox
`)
	absentLocalDocument(t)
	_, _, err := LoadUnified(root)
	if err == nil || !strings.Contains(err.Error(), "declares 2 candies") {
		t.Fatalf("LoadUnified err = %v, want the single-candy manifest refusal naming both candies", err)
	}
}

// TestLinkNodeDefaults_ProjectRepoRootRef proves a reference to the root of a project repository
// composes every candy under its candy/ directory, as the scan provides them.
func TestLinkNodeDefaults_ProjectRepoRootRef(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{
		"github.com/opencharly/layer-proj@v2026.1.1": {
			"charly.yml": "repo: github.com/opencharly/layer-proj\n",
			filepath.Join("candy", "alpha", "charly.yml"): remoteCandy("alpha", gateFull),
		},
	})
	uf := loadDefaultsFixture(t, `basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/layer-proj:v2026.1.1']
mypod:
  pod:
    from: basebox
`)
	if got := uf.Deploy["mypod"].UpdateGate; got != gateFull {
		t.Fatalf("UpdateGate = %q, want the project repo's candy default %q", got, gateFull)
	}
}

// remoteProviding is a manifest holding one candy that declares an endpoint and a mount point.
const remoteProviding = `tool:
  description: remote tool
  step:
    - check: echo tool
      command: "true"
  provide:
    endpoint:
      port-8080: {port: 8080}
  mount:
    data: {path: /data}
`

// TestLinkNodeDefaults_EntryDefaultCoversRemoteCandy proves an entry default expands over the
// endpoints and mount points a remotely composed candy declares (D-DEF-6).
func TestLinkNodeDefaults_EntryDefaultCoversRemoteCandy(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{"github.com/opencharly/layer-tool@v2026.1.1": {"charly.yml": remoteProviding}})
	uf := loadDefaultsFixture(t, `basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/layer-tool:v2026.1.1']
mypod:
  pod:
    from: basebox
    publish:
      default: {}
    mount:
      default: {}
`)
	dn := uf.Deploy["mypod"]
	if _, ok := dn.Publish["port-8080"]; !ok {
		t.Errorf("publish = %v, want the remote candy's port-8080", dn.Publish)
	}
	if _, ok := dn.Mount["data"]; !ok {
		t.Errorf("mount = %v, want the remote candy's data", dn.Mount)
	}
}

// TestLinkNodeDefaults_RemoteCandySibling proves a plain name inside a remote candy names a candy
// of the same repository at the same version, for both the default steps and the covered names.
func TestLinkNodeDefaults_RemoteCandySibling(t *testing.T) {
	stubRemoteRepos(t, map[string]map[string]string{"github.com/opencharly/layer-fam@v2026.1.1": {
		filepath.Join("candy", "top", "charly.yml"):  "top:\n  description: top\n  step:\n    - check: echo top\n      command: \"true\"\n  require: [leaf]\n",
		filepath.Join("candy", "leaf", "charly.yml"): remoteProviding + "  default:\n    update_gate: restart-only\n",
	}})
	uf := loadDefaultsFixture(t, `basebox:
  description: basebox
  from: fedora-src
  require: ['@github.com/opencharly/layer-fam/candy/top:v2026.1.1']
mypod:
  pod:
    from: basebox
    publish:
      default: {}
`)
	dn := uf.Deploy["mypod"]
	if dn.UpdateGate != gateRestart {
		t.Errorf("UpdateGate = %q, want the sibling candy's default", dn.UpdateGate)
	}
	if _, ok := dn.Publish["port-8080"]; !ok {
		t.Errorf("publish = %v, want the sibling candy's port-8080", dn.Publish)
	}
}
