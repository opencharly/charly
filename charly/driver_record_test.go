package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"

	"github.com/opencharly/charly/charly/internal/stage"
)

// realizedBy records that the driver word realized the deployment identity.
func realizedBy(t *testing.T, identity spec.Ref, subsystem, word string) {
	t.Helper()
	store, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(spec.StateKey{Identity: identity, Name: "driver"}, spec.Opaque{subsystem: word}); err != nil {
		t.Fatal(err)
	}
}

// readingCall is the call of a command that reads the deployments of the project of aProjectToRead.
func readingCall(t *testing.T) hostCoreCall {
	t.Helper()
	_, header := aProjectToRead(t)
	var named struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(header, &named); err != nil {
		t.Fatal(err)
	}
	call, known := hostCoreCallByID(named.CallID)
	if !known {
		t.Fatalf("no call %s", named.CallID)
	}
	return call
}

// A lease counts by the status of the driver that realized its holder, whatever driver the host selects since
// (D-DRV-1, D-HW-12).
func TestALeaseCountsByTheDriverThatRealizedItsHolder(t *testing.T) {
	for name, c := range map[string]struct {
		realizing, selected string
		counts              bool
	}{
		"it runs there": {`{"state":"running"}`, `{"state":"absent"}`, true},
		"it is gone":    {`{"state":"absent"}`, `{"state":"running"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			ownStateStore(t)
			drivers := aHostWithDrivers(t, "driver: {pod: docker}\n", "podman", "docker")
			drivers["podman"].answer, drivers["docker"].answer = c.realizing, c.selected
			call := readingCall(t)
			realizedBy(t, "web", "pod", "podman")
			s := &stageHost{ctx: call.Context, call: call}
			if got := s.leaseCounts(call.Context, "web"); got != c.counts {
				t.Errorf("the lease counts: %v, want %v; docker was asked %v", got, c.counts, drivers["docker"].asked)
			}
		})
	}
}

// Once a deployment is realized, every method of it goes to the driver that realized it, whatever the host selects
// since (D-DRV-1); a volume likewise, and an inner node that its outer one's driver drives goes with that one.
func TestEveryMethodOfARealizedDeploymentGoesToItsDriver(t *testing.T) {
	ownStateStore(t)
	drivers := aHostWithDrivers(t, "driver: {pod: docker}\n", "podman", "docker", "kind", "k3s")
	call := readingCall(t)
	ctx, header := aProjectToRead(t)
	realizedBy(t, "web", "pod", "podman")
	realizedBy(t, "work", "kubernetes", "k3s")
	for node, word := range map[string]string{"web": "podman", "work": "k3s", "work.app": "k3s"} {
		for _, d := range drivers {
			d.asked = nil
		}
		if _, err := relayHostRow(ctx, opStatus, "kind:pod", []byte(`{"identity":"`+node+`"}`), header); err != nil && node == "web" {
			t.Fatal(err)
		} else if node == "web" && (len(drivers[word].asked) != 1 || len(drivers["docker"].asked) != 0) {
			t.Errorf("status of %s: %s was asked %q, docker %q", node, word, drivers[word].asked, drivers["docker"].asked)
		}
		load, n, err := call.node("status", spec.Ref(node))
		if err != nil || n == nil {
			t.Fatal(n, err)
		}
		served := func(p provider, err error) string {
			if err != nil {
				return err.Error()
			}
			return string(p.key)
		}
		driver, _, err := call.driven(call.Context, load, n)
		if got := served(driver, err); got != "driver:"+word {
			t.Errorf("a command about %s goes to %s, want %s", node, got, word)
		}
		of := &stageHost{ctx: call.Context, call: call, load: load, n: n}
		if got := served(of.ownerOfKey("kind:pod", "", spec.Ref(node))); got != "driver:"+word {
			t.Errorf("a stage of %s goes to %s, want %s", node, got, word)
		}
		subsystem := map[string]string{"web": "pod", "work": "kubernetes", "work.app": "kubernetes"}[node]
		if d, err := of.Driver(call.Context, spec.Ref(node)); err != nil || d[subsystem] != word {
			t.Errorf("a realization of %s names %v (%v), want %s", node, d, err, word)
		}
	}
	// The state of a deployment is for the plugin of the driver that realized it.
	for word, own := range map[string]bool{"podman": true, "docker": false} {
		repo := "github.com/opencharly/plugin-" + word
		caller := servingPlugin{Key: pluginKey(repo, "b0"), Provide: []spec.Key{spec.Key("driver:" + word)}}
		ctx, header := asking(t, caller, "driver:"+word, "")
		scope, err := hostCallScope(ctx, "get", "web", header)
		if err != nil || scope.OwnsKind("web") != own {
			t.Errorf("driver:%s: the state of web is its own = %v, %v", word, !own, err)
		}
	}
	// A volume goes to the driver recorded for it: one that nothing serves is named.
	realizedBy(t, "work.data", "volume", "gone")
	of := &stageHost{ctx: call.Context}
	if _, err := of.ownerOfKey(stage.VolumeKey, "", "work.data"); err == nil || !strings.Contains(err.Error(), "volume driver gone") {
		t.Errorf("a volume realized by a driver that is gone: %v", err)
	}
}

// A record that cannot be read is an error, never the selection.
func TestAnUnreadableDriverRecordIsAnError(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "", "podman")
	store, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	realizedBy(t, "web", "pod", "podman")
	files, err := filepath.Glob(filepath.Join(store.Dir(), "web", "driver*"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if err := os.WriteFile(files[0], []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if word, err := driverWord(t.Context(), "pod", []spec.Ref{"web"}); err == nil {
		t.Errorf("an unreadable record gives %q", word)
	}
}

// A realization goes to the recorded driver while the deployment is not absent. One its driver says is absent, as one
// removed outside charly is, takes the host's selection again (D-DRV-1).
func TestARealizationOfAnAbsentDeploymentTakesTheSelection(t *testing.T) {
	for name, c := range map[string]struct{ answer, want string }{
		"running":   {`{"state":"running"}`, "podman"},
		"stopped":   {`{"state":"stopped"}`, "podman"},
		"no answer": {`not json`, "podman"},
		"absent":    {`{"state":"absent"}`, "docker"},
	} {
		t.Run(name, func(t *testing.T) {
			ownStateStore(t)
			drivers := aHostWithDrivers(t, "driver: {pod: docker}\n", "podman", "docker")
			drivers["podman"].answer = c.answer
			call := readingCall(t)
			realizedBy(t, "web", "pod", "podman")
			s := &stageHost{ctx: call.Context, call: call}
			d, err := s.Driver(call.Context, "web")
			if err != nil || d["pod"] != c.want {
				t.Errorf("the driver is %v (%v), want %s", d, err, c.want)
			}
			word, _, err := recordedDriver("pod", "web")
			if kept := c.want == "podman"; err != nil || (word == "podman") != kept {
				t.Errorf("the record names %q (%v)", word, err)
			}
		})
	}
}

// A deployment that was never realized takes the selection, and asking for its driver records nothing.
func TestADeploymentThatWasNeverRealizedTakesTheSelection(t *testing.T) {
	ownStateStore(t)
	drivers := aHostWithDrivers(t, "driver: {pod: docker}\n", "docker")
	drivers["docker"].answer = `{"state":"absent"}`
	call := readingCall(t)
	s := &stageHost{ctx: call.Context, call: call}
	if d, err := s.Driver(call.Context, "web"); err != nil || d["pod"] != "docker" || len(drivers["docker"].asked) != 0 {
		t.Errorf("the driver is %v (%v), asked %q", d, err, drivers["docker"].asked)
	}
	if _, found, err := recordedDriver("pod", "web"); err != nil || found {
		t.Errorf("a record was written: %v", err)
	}
	if _, err := s.Driver(call.Context, "gone"); err == nil || !strings.Contains(err.Error(), "no node of the call") {
		t.Errorf("the driver of no node: %v", err)
	}
}

// What cannot be read or forgotten is an error, never the selection.
func TestADriverThatCannotBeToldIsAnError(t *testing.T) {
	ownStateStore(t)
	drivers := aHostWithDrivers(t, "driver: {pod: docker}\n", "podman", "docker")
	drivers["podman"].answer = `{"state":"absent"}`
	call := readingCall(t)
	s := &stageHost{ctx: call.Context, call: call}
	store, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	realizedBy(t, "web", "pod", "podman")
	dir := filepath.Join(store.Dir(), "web")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	d, err := s.Driver(call.Context, "web")
	if chmod := os.Chmod(dir, 0o700); chmod != nil {
		t.Fatal(chmod)
	}
	if err == nil {
		t.Errorf("a record that cannot be forgotten gives %v", d)
	}
	files, err := filepath.Glob(filepath.Join(dir, "driver*"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if err := os.WriteFile(files[0], []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Driver(call.Context, "web"); err == nil {
		t.Errorf("an unreadable record gives %v", d)
	}
}

// Where charly never realized the node an inner one is driven with, the inner node's own record says its driver; once
// charly did, that node's record decides, the selection when it is absent (D-DRV-1).
func TestTheRecordOfAnInnerNodeCountsWhereItsOuterWasNeverRealized(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "driver: {kubernetes: kind}\n", "kind")
	records := []spec.Ref{"work", "work.app"}
	word := func() string {
		t.Helper()
		got, err := driverWord(t.Context(), "kubernetes", records)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	realizedBy(t, "work.app", "kubernetes", "k3s")
	if got := word(); got != "k3s" {
		t.Errorf("an outer node never realized: %s", got)
	}
	realizedBy(t, "work", "kubernetes", "k0s")
	if got := word(); got != "k0s" {
		t.Errorf("a realized outer node: %s", got)
	}
	store, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(spec.StateKey{Identity: "work", Name: "driver"}, spec.Opaque{}); err != nil {
		t.Fatal(err)
	}
	if got := word(); got != "kind" {
		t.Errorf("an absent outer node: %s", got)
	}
}

// The lease of an inner node counts by the status of the driver of the node it is driven with (D-DRV-1, D-HW-12).
func TestTheLeaseOfAnInnerNodeCountsByItsOuterDriver(t *testing.T) {
	ownStateStore(t)
	drivers := aHostWithDrivers(t, "driver: {pod: docker}\n", "docker", "kind", "k3s")
	drivers["docker"].answer, drivers["kind"].answer, drivers["k3s"].answer = `{"state":"absent"}`, `{"state":"absent"}`, `{"state":"running"}`
	call := readingCall(t)
	realizedBy(t, "work", "kubernetes", "k3s")
	s := &stageHost{ctx: call.Context, call: call}
	if !s.leaseCounts(call.Context, "work.app") {
		t.Errorf("the lease does not count: docker asked %q, kind %q", drivers["docker"].asked, drivers["kind"].asked)
	}
}

// An inner node whose outer one was never realized keeps its own driver, and its own status says when it is absent.
func TestARealizedInnerNodeKeepsItsDriverUntilItIsAbsent(t *testing.T) {
	for name, c := range map[string]struct{ answer, want string }{
		"running": {`{"state":"running"}`, "k3s"},
		"absent":  {`{"state":"absent"}`, "kind"},
	} {
		t.Run(name, func(t *testing.T) {
			ownStateStore(t)
			drivers := aHostWithDrivers(t, "driver: {kubernetes: kind}\n", "kind", "k3s")
			drivers["k3s"].answer = c.answer
			call := readingCall(t)
			realizedBy(t, "work.app", "kubernetes", "k3s")
			s := &stageHost{ctx: call.Context, call: call}
			d, err := s.Driver(call.Context, "work.app")
			if err != nil || d["kubernetes"] != c.want {
				t.Errorf("the driver is %v (%v), want %s", d, err, c.want)
			}
			if asked := strings.Join(drivers["k3s"].asked, ""); !strings.Contains(asked, `"identity":"work.app"`) {
				t.Errorf("the driver was asked %s, want the inner node", asked)
			}
		})
	}
}

// A lease whose holder cannot be asked about counts: whether a command holds the deployment cannot be told (D-HW-12).
func TestALeaseCountsWhereTheHoldCannotBeTold(t *testing.T) {
	ownStateStore(t)
	drivers := aHostWithDrivers(t, "driver: {pod: podman}\n", "podman")
	drivers["podman"].answer = `{"state":"stopped"}`
	call := readingCall(t)
	s := &stageHost{ctx: call.Context, call: call}
	if s.leaseCounts(call.Context, "web") {
		t.Fatal("the lease of a stopped deployment counts")
	}
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		t.Fatal(err)
	}
	path := deploymentLockPath(state, "web")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if !s.leaseCounts(call.Context, "web") {
		t.Error("the lease does not count")
	}
}

// The driver of an inner node is not told where its own record cannot be read, even when the outer one names a word.
func TestAnUnreadableRecordOfAnInnerNodeIsAnError(t *testing.T) {
	ownStateStore(t)
	aHostWithDrivers(t, "driver: {kubernetes: kind}\n", "kind", "k3s")
	call := readingCall(t)
	s := &stageHost{ctx: call.Context, call: call}
	realizedBy(t, "work", "kubernetes", "k3s")
	realizedBy(t, "work.app", "kubernetes", "k3s")
	store, err := hostStateStore()
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(store.Dir(), "work.app", "driver*"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if err := os.WriteFile(files[0], []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Driver(call.Context, "work.app"); err == nil {
		t.Errorf("an unreadable record gives %v", d)
	}
}
