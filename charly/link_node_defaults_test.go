package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// absentLocalDocument points the local document at a path that does not exist, so only the
// project's own steps are in play.
func absentLocalDocument(t *testing.T) {
	t.Helper()
	t.Setenv(spec.DeployConfigEnv, filepath.Join(t.TempDir(), "absent.yml"))
}

// loadDefaultsFixture writes body to a fresh project and loads it.
func loadDefaultsFixture(t *testing.T, body string) *spec.UnifiedFile {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", body)
	absentLocalDocument(t)
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	return uf
}

// The three valid update_gate words (a closed vocabulary) give the tests distinct values.
const (
	gateSkip    = "skip"
	gateRestart = "restart-only"
	gateFull    = "full"
)

// TestLinkNodeDefaults_DocumentDefaultReachesDeployment proves the effective document `default:`'s
// node form reaches a deployment that names none of it (D-DEF-2, D-DEF-3).
func TestLinkNodeDefaults_DocumentDefaultReachesDeployment(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  update_gate: skip
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy: %v", uf.Deploy)
	}
	if dn.UpdateGate != gateSkip {
		t.Fatalf("UpdateGate = %q, want the document default %q", dn.UpdateGate, gateSkip)
	}
}

// TestLinkNodeDefaults_OriginBoxBeforeDocument proves the `from:`/`image:` origin's `default:` is
// more specific than the document's (D-DEF-3).
func TestLinkNodeDefaults_OriginBoxBeforeDocument(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  update_gate: skip
basebox:
  candy:
    base: quay.io/fedora/fedora:43
    default:
      update_gate: full
mypod:
  pod:
    image: basebox
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != gateFull {
		t.Fatalf("UpdateGate = %q, want the origin box's %q over the document's", dn.UpdateGate, gateFull)
	}
}

// TestLinkNodeDefaults_ComposedCandyBeforeBox proves the candies a box composes are a less
// specific step than the box's own `default:` (D-DEF-3).
func TestLinkNodeDefaults_ComposedCandyBeforeBox(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  update_gate: full
candya:
  candy:
    description: candy a
    plan:
      - run: echo a
    default:
      update_gate: full
candyb:
  candy:
    description: candy b
    plan:
      - run: echo b
    default:
      update_gate: restart-only
basebox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [candya, candyb]
    default:
      update_gate: skip
mypod:
  pod:
    image: basebox
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != gateSkip {
		t.Fatalf("UpdateGate = %q, want the box's own default %q over its candies", dn.UpdateGate, gateSkip)
	}
}

// TestLinkNodeDefaults_NearestCandyWins proves the later composed candy is the nearer step when
// the box names no default of its own.
func TestLinkNodeDefaults_NearestCandyWins(t *testing.T) {
	uf := loadDefaultsFixture(t, `candya:
  candy:
    description: candy a
    plan:
      - run: echo a
    default:
      update_gate: full
candyb:
  candy:
    description: candy b
    plan:
      - run: echo b
    default:
      update_gate: restart-only
basebox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [candya, candyb]
mypod:
  pod:
    image: basebox
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != gateRestart {
		t.Fatalf("UpdateGate = %q, want the later (nearer) candy's %q", dn.UpdateGate, gateRestart)
	}
}

// TestLinkNodeDefaults_BaseChainBeforeComposedCandy proves the `from:` origin (a box's `default:`,
// walked through its base chain) is MORE specific than the candies the box composes: the base
// box's `default:` wins over the direct box's composed candy (DESIGN §14.5). The case is built on
// a synthetic walk envelope because a box `from:` a local base box is the DESIGN target, not yet
// authorable at the pinned spec (`#Box.from` is the builder selector there).
func TestLinkNodeDefaults_BaseChainBeforeComposedCandy(t *testing.T) {
	lp := &spec.LoadedProject{Docs: []spec.LoadedDoc{{
		SrcLabel: "synthetic",
		Project: spec.ParsedProject{Nodes: []spec.ParsedNode{
			{Name: "basebox", Disc: "candy", Body: spec.RawBody(`{"base":"quay.io/fedora/fedora:43","default":{"update_gate":"skip"}}`)},
			{Name: "composed", Disc: "candy", Body: spec.RawBody(`{"description":"composed","plan":[{"run":"echo hi"}],"default":{"update_gate":"full"}}`)},
			{Name: "mainbox", Disc: "candy", Body: spec.RawBody(`{"from":"basebox","candy":["composed"],"description":"main"}`)},
			{Name: "mypod", Disc: "pod", Body: spec.RawBody(`{"image":"mainbox"}`)},
		}},
	}}}
	if err := linkNodeDefaults(lp, false); err != nil {
		t.Fatalf("linkNodeDefaults: %v", err)
	}
	var pod map[string]any
	for i := range lp.Docs[0].Project.Nodes {
		if lp.Docs[0].Project.Nodes[i].Name == "mypod" {
			if err := json.Unmarshal(lp.Docs[0].Project.Nodes[i].Body, &pod); err != nil {
				t.Fatal(err)
			}
		}
	}
	if pod["update_gate"] != gateSkip {
		t.Fatalf("UpdateGate = %v, want the base chain's %q over the composed candy", pod["update_gate"], gateSkip)
	}
}

// TestLinkNodeDefaults_NodeDefaultReachesChildWorkload proves a node's own `default:` is the
// nearest node-level step for the nodes written in it (DESIGN §14.5: a cluster for its workloads).
func TestLinkNodeDefaults_NodeDefaultReachesChildWorkload(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  update_gate: skip
basebox:
  candy:
    base: quay.io/fedora/fedora:43
parent:
  pod:
    image: basebox
    default:
      update_gate: restart-only
    child:
      pod:
        image: basebox
`)
	parent, ok := uf.Deploy["parent"]
	if !ok {
		t.Fatalf("parent not in Deploy")
	}
	if parent.UpdateGate != gateSkip {
		t.Fatalf("parent UpdateGate = %q, want the document default %q (its own default: is for its workloads)", parent.UpdateGate, gateSkip)
	}
	var childNode *spec.DeployNode
	for i := range parent.Member {
		if parent.Member[i].Name == "child" {
			childNode = parent.Member[i].Node
		}
	}
	if childNode == nil {
		t.Fatalf("parent carries no child member: %+v", parent.Member)
	}
	if childNode.UpdateGate != gateRestart {
		t.Fatalf("child member UpdateGate = %q, want the parent's nearest node default %q", childNode.UpdateGate, gateRestart)
	}
}

// TestLinkNodeDefaults_NullClears proves D-DEF-5: an explicit null in the more specific step
// clears what a less specific step supplied.
func TestLinkNodeDefaults_NullClears(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  update_gate: full
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
    update_gate: null
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != "" {
		t.Fatalf("UpdateGate = %q, want the deployment's explicit null to clear the default", dn.UpdateGate)
	}
}

// TestLinkNodeDefaults_EntryDefault proves D-DEF-4: inside a map of named entries (`publish:`),
// the reserved key `default` is the entry default, applied to every entry, and not itself an
// entry a plugin sees.
func TestLinkNodeDefaults_EntryDefault(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  publish:
    default: {address: "0.0.0.0"}
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
    publish:
      web: {port: 8080}
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	web, ok := dn.Publish["web"]
	if !ok {
		t.Fatalf("publish web = %v, want the named entry", dn.Publish)
	}
	if web.Address != "0.0.0.0" {
		t.Fatalf("web.Address = %q, want the entry default's address", web.Address)
	}
	if _, isEntry := dn.Publish["default"]; isEntry {
		t.Fatalf("publish carries a `default` entry after resolution: %v", dn.Publish)
	}
}

// TestLinkNodeDefaults_EntryDefaultIsNotConsumedByTheFirstNode proves a shared document step is
// not mutated by one node's resolution: two deployments each named `web` get the same entry
// default.
func TestLinkNodeDefaults_EntryDefaultIsNotConsumedByTheFirstNode(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  publish:
    default: {address: "0.0.0.0"}
basebox:
  candy:
    base: quay.io/fedora/fedora:43
podone:
  pod:
    image: basebox
    publish:
      web: {port: 8080}
podtwo:
  pod:
    image: basebox
    publish:
      web: {port: 8081}
`)
	for _, name := range []string{"podone", "podtwo"} {
		dn, ok := uf.Deploy[name]
		if !ok {
			t.Fatalf("%s not in Deploy", name)
		}
		web, ok := dn.Publish["web"]
		if !ok || web.Address != "0.0.0.0" {
			t.Fatalf("%s publish web = %+v, want the entry default's address on every node", name, dn.Publish)
		}
	}
}

// TestLinkNodeDefaults_GenericShapeReachesRawBody proves the resolver is generic by SHAPE: a
// node-form field the typed Deploy does not carry yet (mount) still merges into the raw walk
// envelope the plugins receive.
func TestLinkNodeDefaults_GenericShapeReachesRawBody(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `default:
  mount:
    data: {path: /data}
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
`)
	absentLocalDocument(t)
	data, err := os.ReadFile(filepath.Join(root, "charly.yml"))
	if err != nil {
		t.Fatal(err)
	}
	lp, err := hostWalkProject(root, data)
	if err != nil {
		t.Fatalf("hostWalkProject: %v", err)
	}
	var pod map[string]any
	for _, n := range lp.Docs[0].Project.Nodes {
		if n.Name == "mypod" {
			if err := json.Unmarshal(n.Body, &pod); err != nil {
				t.Fatal(err)
			}
		}
	}
	mount, ok := pod["mount"].(map[string]any)
	if !ok {
		t.Fatalf("resolved pod body carries no mount: %v", pod)
	}
	dataMount, ok := mount["data"].(map[string]any)
	if !ok || dataMount["path"] != "/data" {
		t.Fatalf("mount.data = %v, want the document default's path", mount["data"])
	}
}

// TestLinkNodeDefaults_DiscoveredCandyDefault proves a `default:` on a DISCOVERED candy (a
// candy/<name>/charly.yml the walk folds after the documents) reaches the deploy that composes it,
// and is stripped before the closed value gate.
func TestLinkNodeDefaults_DiscoveredCandyDefault(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `discover:
  - path: candy
    recursive: true
default:
  update_gate: skip
basebox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [mycandy]
mypod:
  pod:
    image: basebox
`)
	writeFixture(t, root, "candy/mycandy/charly.yml", `mycandy:
  candy:
    description: discovered candy
    plan:
      - run: echo hi
    default:
      update_gate: full
`)
	absentLocalDocument(t)
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != gateFull {
		t.Fatalf("UpdateGate = %q, want the discovered candy's %q", dn.UpdateGate, gateFull)
	}
}

// TestLinkNodeDefaults_ImportedDocumentDefaultReachesDeploy proves the project's effective
// document step is the first non-null `default:` in walk order: a flat import's `default:` reaches
// the deploy when the root names none.
func TestLinkNodeDefaults_ImportedDocumentDefaultReachesDeploy(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `import:
  - inc.yml
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
`)
	writeFixture(t, root, "inc.yml", `default:
  update_gate: full
`)
	absentLocalDocument(t)
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != gateFull {
		t.Fatalf("UpdateGate = %q, want the imported document's %q", dn.UpdateGate, gateFull)
	}
}

// TestLinkNodeDefaults_LocalDocumentNullClearsNodeDefault proves a local document's explicit null
// clears the project's node-form default before the per-node pass (D-DEF-5 across documents).
func TestLinkNodeDefaults_LocalDocumentNullClearsNodeDefault(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `default:
  update_gate: full
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
`)
	writeLocalDocument(t, "default:\n  update_gate: null\n")
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if dn.UpdateGate != "" {
		t.Fatalf("UpdateGate = %q, want the local document's null to clear the project default", dn.UpdateGate)
	}
}

// TestLinkNodeDefaults_LeafVenueDefaultReachesWorkload proves a leaf venue (a cluster) is not
// itself a resolution target — its own body keeps its schema-declared `default:` and gains no
// pod/vm field — while its `default:` is the nearest step for the workloads written in it.
func TestLinkNodeDefaults_LeafVenueDefaultReachesWorkload(t *testing.T) {
	lp := &spec.LoadedProject{
		Docs: []spec.LoadedDoc{{
			SrcLabel: "synthetic",
			Project: spec.ParsedProject{Nodes: []spec.ParsedNode{{
				Name: "cluster",
				Disc: "kubernetes",
				Body: spec.RawBody(`{"box":"cluster-box","default":{"update_gate":"restart-only"}}`),
				Children: []*spec.ParsedNode{{
					Name: "workload",
					Disc: "pod",
					Body: spec.RawBody(`{"image":"basebox"}`),
				}},
			}}},
		}},
	}
	if err := linkNodeDefaults(lp, false); err != nil {
		t.Fatalf("linkNodeDefaults: %v", err)
	}
	var cluster map[string]any
	if err := json.Unmarshal(lp.Docs[0].Project.Nodes[0].Body, &cluster); err != nil {
		t.Fatal(err)
	}
	if _, gained := cluster["update_gate"]; gained {
		t.Fatalf("leaf venue body gained a node-form field: %v", cluster)
	}
	if _, kept := cluster["default"]; !kept {
		t.Fatalf("leaf venue lost its schema-declared default: %v", cluster)
	}
	var workload map[string]any
	if err := json.Unmarshal(lp.Docs[0].Project.Nodes[0].Children[0].Body, &workload); err != nil {
		t.Fatal(err)
	}
	if workload["update_gate"] != gateRestart {
		t.Fatalf("workload update_gate = %v, want the cluster default %q", workload["update_gate"], gateRestart)
	}
}

// TestLinkNodeDefaults_ReservedDefaultEntity proves the loader refuses a top-level ENTITY named
// `default`, naming the reserved word (D-DEF-2), instead of the CUE shape error.
func TestLinkNodeDefaults_ReservedDefaultEntity(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `basebox:
  candy:
    base: quay.io/fedora/fedora:43
default:
  pod:
    image: basebox
`)
	absentLocalDocument(t)
	_, _, err := LoadUnified(root)
	if err == nil {
		t.Fatal("LoadUnified accepted a top-level entity named default")
	}
	if !strings.Contains(err.Error(), "reserved") || !strings.Contains(err.Error(), "default") {
		t.Fatalf("error = %v, want it to name the reserved word `default`", err)
	}
}

// TestLinkNodeDefaults_DocumentDefaultStillAccepted proves the reserved-name check does not refuse
// a genuine document `default:` directive.
func TestLinkNodeDefaults_DocumentDefaultStillAccepted(t *testing.T) {
	uf := loadDefaultsFixture(t, `default:
  image_registry: ghcr.io/opencharly
  update_gate: skip
basebox:
  candy:
    base: quay.io/fedora/fedora:43
mypod:
  pod:
    image: basebox
`)
	if uf.Default == nil || uf.Default.ImageRegistry != "ghcr.io/opencharly" {
		t.Fatalf("Default = %+v, want the document directive's image_registry", uf.Default)
	}
}

// loadSameNameBoxAndCandy loads a project that discovers a layer candy and a box sharing the name
// `web` (candy/web and box/web, the layout of a family repository whose box is named for its own
// candy). The box composes the candy, and the pod `webpod` deploys the box by that shared name.
// candyExtra and boxExtra are appended to the candy's and the box's bodies.
func loadSameNameBoxAndCandy(t *testing.T, candyExtra, boxExtra string) spec.DeployNode {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `discover:
  - path: candy
    recursive: true
  - path: box
    recursive: true
webpod:
  pod:
    image: web
`)
	writeFixture(t, root, "candy/web/charly.yml", `web:
  candy:
    description: the web layer
    plan:
      - run: echo web
`+candyExtra)
	writeFixture(t, root, "box/web/charly.yml", `web:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [web]
`+boxExtra)
	absentLocalDocument(t)
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	dn, ok := uf.Deploy["webpod"]
	if !ok {
		t.Fatalf("webpod not in Deploy: %v", uf.Deploy)
	}
	return dn
}

const candyGateRestart = `    default:
      update_gate: restart-only
`

// TestLinkNodeDefaults_BoxOriginNamedLikeItsCandy proves a deployment's `image:` origin resolves
// to the BOX when a layer candy shares the box's name, so the box's `default:` is applied over its
// candy's (DESIGN §14.5: the `from:` origin is a box; the candies the box composes are a separate,
// less specific step).
func TestLinkNodeDefaults_BoxOriginNamedLikeItsCandy(t *testing.T) {
	dn := loadSameNameBoxAndCandy(t, candyGateRestart, `    default:
      update_gate: full
`)
	if dn.UpdateGate != gateFull {
		t.Fatalf("UpdateGate = %q, want the box's own default %q", dn.UpdateGate, gateFull)
	}
}

// TestLinkNodeDefaults_CandyNamedLikeItsBox proves the other edge of the same pair: the box's
// `candy:` reference resolves to the LAYER candy of that name, never to the box itself, so the
// candy's `default:` reaches the deployment when the box sets none.
func TestLinkNodeDefaults_CandyNamedLikeItsBox(t *testing.T) {
	dn := loadSameNameBoxAndCandy(t, candyGateRestart, "")
	if dn.UpdateGate != gateRestart {
		t.Fatalf("UpdateGate = %q, want the composed candy's default %q", dn.UpdateGate, gateRestart)
	}
}

// TestLinkNodeDefaults_EntryDefaultCoversCandyNamedLikeItsBox proves the D-DEF-6 expansion walks
// the same scoped edges: the box's `publish:` entry default expands over the endpoint its
// same-named candy provides.
func TestLinkNodeDefaults_EntryDefaultCoversCandyNamedLikeItsBox(t *testing.T) {
	dn := loadSameNameBoxAndCandy(t, `    provide:
      endpoint:
        page:
          port: 8080
          protocol: http
`, `    default:
      publish:
        default: {}
`)
	if _, ok := dn.Publish["page"]; !ok {
		t.Fatalf("publish = %v, want the candy's endpoint page expanded from the box's entry default", dn.Publish)
	}
}

// TestLinkNodeDefaults_BaseBoxDefaultsReachDeployment pins opencharly/charly#1654: a deployment of
// a box written `base: parent` receives the `default:` of the parent box's composed candy, because
// the defaults chain walks the box's origin (`base:` in the legacy wrapper form, `from:` in the
// keyless form) like any other.
func TestLinkNodeDefaults_BaseBoxDefaultsReachDeployment(t *testing.T) {
	uf := loadDefaultsFixture(t, `envcandy:
  candy:
    description: sets an env default
    default:
      update_gate: restart-only
parentbox:
  candy:
    base: quay.io/fedora/fedora:43
    candy:
      - envcandy
childbox:
  candy:
    base: parentbox
mypod:
  pod:
    image: childbox
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy: %v", uf.Deploy)
	}
	if dn.UpdateGate != gateRestart {
		t.Fatalf("UpdateGate = %q, want the base box's candy default %q", dn.UpdateGate, gateRestart)
	}
}
