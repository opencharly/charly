package main

// link_entry_covers_test.go — D-DEF-6: an entry default expands over the declarations its
// map covers (DESIGN §14.5). The covered set is the schema's cover table (spec.FieldCovers),
// so these tests exercise the real LoadUnified generator, not a hand-built body.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestLinkNodeDefaults_EntryDefaultExpandsOverProvidedEndpoint proves D-DEF-6 for `publish`:
// a box that provides endpoint `page` and writes `publish: {default: {}}` yields a `page`
// publication, though neither the box nor the deployment names it as an entry.
func TestLinkNodeDefaults_EntryDefaultExpandsOverProvidedEndpoint(t *testing.T) {
	uf := loadDefaultsFixture(t, `pagecandy:
  description: a candy that provides the page endpoint
  step:
    - check: echo page
      command: "true"
  provide:
    endpoint:
      page:
        port: 8080
        protocol: http
pagebox:
  description: page box
  from: fedora-src
  require: [pagecandy]
  default:
    publish:
      default: {}
mypod:
  pod:
    image: pagebox
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	if _, ok := dn.Publish["page"]; !ok {
		t.Fatalf("publish = %v, want the declared endpoint page expanded from the entry default", dn.Publish)
	}
	if _, isEntry := dn.Publish["default"]; isEntry {
		t.Fatalf("publish carries a `default` entry after resolution: %v", dn.Publish)
	}
}

// TestLinkNodeDefaults_EntryDefaultExpandsOverDeclaredMount proves D-DEF-6 for `mount`: a
// candy that declares mount point `cache` plus a deployment that writes
// `mount: {default: {type: bind}}` yields a `cache` entry carrying the default's fields.
func TestLinkNodeDefaults_EntryDefaultExpandsOverDeclaredMount(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", fedoraSourceNodes+`cachecandy:
  description: a candy that declares the cache mount point
  step:
    - check: echo cache
      command: "true"
  mount:
    cache:
      path: /var/cache/web
basebox:
  description: basebox
  from: fedora-src
  require: [cachecandy]
mypod:
  pod:
    image: basebox
    mount:
      default:
        type: bind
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
	cache, ok := mount["cache"].(map[string]any)
	if !ok {
		t.Fatalf("mount = %v, want the declared mount point cache expanded from the entry default", mount)
	}
	if cache["type"] != "bind" {
		t.Fatalf("mount.cache = %v, want the entry default's type bind", cache)
	}
	if _, isEntry := mount["default"]; isEntry {
		t.Fatalf("mount carries a `default` entry after resolution: %v", mount)
	}
}

// TestLinkNodeDefaults_AuthoredEntryWinsOverDeclaredExpansion proves an explicitly authored
// entry still wins: it keeps its own fields, receives the entry default underneath, and a
// sibling declaration is expanded beside it.
func TestLinkNodeDefaults_AuthoredEntryWinsOverDeclaredExpansion(t *testing.T) {
	uf := loadDefaultsFixture(t, `pagecandy:
  description: a candy that provides two endpoints
  step:
    - check: echo page
      command: "true"
  provide:
    endpoint:
      page:
        port: 8080
        protocol: http
      api:
        port: 8081
        protocol: http
pagebox:
  description: page box
  from: fedora-src
  require: [pagecandy]
  default:
    publish:
      default:
        address: "0.0.0.0"
mypod:
  pod:
    image: pagebox
    publish:
      page:
        port: 9999
`)
	dn, ok := uf.Deploy["mypod"]
	if !ok {
		t.Fatalf("mypod not in Deploy")
	}
	page, ok := dn.Publish["page"]
	if !ok {
		t.Fatalf("publish = %v, want the authored page entry", dn.Publish)
	}
	if page.Port == nil || page.Port.Pinned != 9999 {
		t.Fatalf("page.Port = %+v, want the authored %d over the entry default", page.Port, 9999)
	}
	if page.Address != "0.0.0.0" {
		t.Fatalf("page.Address = %q, want the entry default's address under the authored entry", page.Address)
	}
	api, ok := dn.Publish["api"]
	if !ok {
		t.Fatalf("publish = %v, want the declared endpoint api expanded beside the authored entry", dn.Publish)
	}
	if api.Address != "0.0.0.0" {
		t.Fatalf("api.Address = %q, want the entry default's address", api.Address)
	}
}

// TestExpandEntryDefaults_UnmarkedMapCoversNothing proves D-DEF-6's other half: only a map
// the schema marks (and so only a field the cover table put in `declared`) expands over
// declarations. An unmarked map keeps its own entries alone — here it holds only its entry
// default, so it resolves empty.
func TestExpandEntryDefaults_UnmarkedMapCoversNothing(t *testing.T) {
	body := map[string]any{
		"publish": map[string]any{"default": map[string]any{}},
		"widget":  map[string]any{"default": map[string]any{"x": "y"}},
	}
	expandEntryDefaults(body, map[string]map[string]bool{"publish": {"page": true}})
	pub := body["publish"].(map[string]any)
	if _, ok := pub["page"]; !ok {
		t.Fatalf("publish = %v, want the declared page entry", pub)
	}
	widget := body["widget"].(map[string]any)
	if len(widget) != 0 {
		t.Fatalf("widget = %v, want an unmarked map to gain no declared entries", widget)
	}
}

// resolvedPodBody walks a project and returns the resolved body of node name.
func resolvedPodBody(t *testing.T, doc, name string) map[string]any {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", fedoraSourceNodes+doc)
	absentLocalDocument(t)
	data, err := os.ReadFile(filepath.Join(root, "charly.yml"))
	if err != nil {
		t.Fatal(err)
	}
	lp, err := hostWalkProject(root, data)
	if err != nil {
		t.Fatalf("hostWalkProject: %v", err)
	}
	for _, n := range lp.Docs[0].Project.Nodes {
		if n.Name == name {
			var body map[string]any
			if err := json.Unmarshal(n.Body, &body); err != nil {
				t.Fatal(err)
			}
			return body
		}
	}
	t.Fatalf("%s not in the resolved project", name)
	return nil
}

const schemaStepCandies = `cachecandy:
  description: a candy that declares two mount points
  step:
    - check: echo cache
      command: "true"
  mount:
    cache:
      path: /var/cache/web
    data:
      path: /var/lib/web
basebox:
  description: basebox
  from: fedora-src
  require: [cachecandy]
`

// TestLinkNodeDefaults_SchemaStepMountsEveryDeclaredMountPoint proves the schema's own step of the
// defaults chain (D-DEF-3) for `mount` (D-VOL-2): a pod that writes no `mount:` resolves one entry
// per mount point its box declares, through the generated spec.FieldDefaults table.
func TestLinkNodeDefaults_SchemaStepMountsEveryDeclaredMountPoint(t *testing.T) {
	pod := resolvedPodBody(t, schemaStepCandies+`mypod:
  pod:
    image: basebox
`, "mypod")
	mount, ok := pod["mount"].(map[string]any)
	if !ok {
		t.Fatalf("resolved pod body carries no mount: %v", pod)
	}
	for _, key := range []string{"cache", "data"} {
		if _, ok := mount[key].(map[string]any); !ok {
			t.Errorf("mount = %v, want the declared mount point %q from the schema step", mount, key)
		}
	}
	if _, isEntry := mount["default"]; isEntry {
		t.Fatalf("mount carries a `default` entry after resolution: %v", mount)
	}
}

// TestLinkNodeDefaults_SchemaStepUnderAuthoredMount proves the schema step is the least specific:
// an entry the deployment writes keeps its own fields, and the other declared mount point is still
// mounted.
func TestLinkNodeDefaults_SchemaStepUnderAuthoredMount(t *testing.T) {
	pod := resolvedPodBody(t, schemaStepCandies+`mypod:
  pod:
    image: basebox
    mount:
      cache:
        type: bind
        host: /srv/cache
`, "mypod")
	mount, _ := pod["mount"].(map[string]any)
	cache, _ := mount["cache"].(map[string]any)
	if cache["host"] != "/srv/cache" || cache["type"] != "bind" {
		t.Fatalf("mount.cache = %v, want the authored entry", cache)
	}
	if _, ok := mount["data"].(map[string]any); !ok {
		t.Fatalf("mount = %v, want the declared mount point data beside the authored entry", mount)
	}
}

// TestLinkNodeDefaults_SchemaStepAddsNothingWithoutMountPoints proves the step expands over
// declarations only: a pod whose box declares no mount point resolves no `mount:`.
func TestLinkNodeDefaults_SchemaStepAddsNothingWithoutMountPoints(t *testing.T) {
	pod := resolvedPodBody(t, `plaincandy:
  description: a candy with no mount point
  step:
    - check: echo plain
      command: "true"
plainbox:
  description: plain box
  from: fedora-src
  require: [plaincandy]
mypod:
  pod:
    image: plainbox
`, "mypod")
	if m, ok := pod["mount"].(map[string]any); ok && len(m) > 0 {
		t.Fatalf("mount = %v, want none for a box with no mount point", m)
	}
}
