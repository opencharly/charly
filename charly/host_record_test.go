package main

import (
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// TestAPluginKeepsItsRecordsWhenItMovesToAnotherRelease (D-PROTO-14): a record belongs to the plugin, which every
// release of its repository is, and no other plugin reads it.
func TestAPluginKeepsItsRecordsWhenItMovesToAnotherRelease(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	store, err := statestore.OpenDefault()
	if err != nil {
		t.Fatal(err)
	}
	const repo = "github.com/acme/plugin-ask"
	header := []byte(`{"call_id":"c-record"}`)
	recordCoreCall("c-record", hostCoreCall{Key: "kind:ask", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall("c-record") })
	as := func(key string) *statestore.Scope {
		knowCaller(t, servingPlugin{Key: key, Provide: []spec.Key{"kind:ask"}})
		scope, err := hostCallScope(withHostCaller(t.Context(), key), "get", "", header)
		if err != nil {
			t.Fatal(err)
		}
		return scope
	}
	put := &pb.PutInput{Put: []byte(`{"record":{"n":1},"key":"last"}`), HeaderJson: header}
	if _, err := store.ServePut(as(pluginKey(repo, "a1")), put); err != nil {
		t.Fatal(err)
	}
	get := &pb.GetInput{Get: []byte(`{"record":"last"}`), HeaderJson: header}
	if out, err := store.ServeGet(as(pluginKey(repo, "b2")), get); err != nil || string(out.GetGet()) != `{"record":{"n":1}}` {
		t.Errorf("the next release reads %s, %v", out.GetGet(), err)
	}
	if out, err := store.ServeGet(as(pluginKey("github.com/other/plugin-ask", "a1")), get); err == nil {
		t.Errorf("another plugin reads %s", out.GetGet())
	}
}

// TestAProjectsOwnPluginIsThePluginOfItsRepository (D-PLUG-1): a plugin candy of the project itself has the records,
// the secrets and the section of the plugin its `repo:` names, wherever the project stands.
func TestAProjectsOwnPluginIsThePluginOfItsRepository(t *testing.T) {
	dir := writeTree(t, map[string]string{"charly.yml": "repo: acme/plugin-ask\nask:\n  module: m\n  provide: {subcommand: {ask: {}}}\n"})
	r, err := openProject(dir, "", nil, repoSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ask, err := r.serving("subcommand:ask.ask")
	if err != nil {
		t.Fatal(err)
	}
	knowCaller(t, ask)
	if got := (hostCoreCall{Caller: ask.Key}).pluginRepo(); got != "github.com/acme/plugin-ask" {
		t.Errorf("the plugin %s is of the repository %q", ask.Key, got)
	}
}
