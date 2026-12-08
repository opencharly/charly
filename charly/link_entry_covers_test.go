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
  candy:
    description: a candy that provides the page endpoint
    plan:
      - run: echo page
    provide:
      endpoint:
        page:
          port: 8080
          protocol: http
pagebox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [pagecandy]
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
	writeFixture(t, root, "charly.yml", `cachecandy:
  candy:
    description: a candy that declares the cache mount point
    plan:
      - run: echo cache
    mount:
      cache:
        path: /var/cache/web
basebox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [cachecandy]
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
  candy:
    description: a candy that provides two endpoints
    plan:
      - run: echo page
    provide:
      endpoint:
        page:
          port: 8080
          protocol: http
        api:
          port: 8081
          protocol: http
pagebox:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [pagecandy]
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
