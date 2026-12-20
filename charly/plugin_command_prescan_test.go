package main

import (
	"context"
	"maps"
	"testing"
)

// TestCommandPrescan_RegisterAndCollect proves the prescan→grammar path: a declared external
// command word (registerDeclaredExternalCommand, as the byte-gated prescanPluginManifest does)
// surfaces in declaredExternalCommandIdentities AND collectExternalCommandPlugins builds a
// grammar holder + a dispatch entry for it — so `charly <word>` parses before the binary is
// resolved (the resolve + syscall.Exec are deferred to dispatch). A capability that names a
// parent has no core command to nest under, so it gets neither a holder nor a dispatch entry.
func TestCommandPrescan_RegisterAndCollect(t *testing.T) {
	declaredDeployMu.Lock()
	saved := maps.Clone(declaredExternalCommand)
	declaredDeployMu.Unlock()
	t.Cleanup(func() {
		declaredDeployMu.Lock()
		declaredExternalCommand = saved
		declaredDeployMu.Unlock()
	})

	registerDeclaredExternalCommand("zzprescancmd", "")
	registerDeclaredExternalCommand("zznestedcmd", "zzparent")
	ids := declaredExternalCommandIdentities()
	if _, ok := ids[providerKey(ClassCommand, "zzprescancmd", "")]; !ok {
		t.Fatal("declaredExternalCommandIdentities missing the prescanned top-level word")
	}
	if p, ok := ids[providerKey(ClassCommand, "zznestedcmd", "zzparent")]; !ok || p != "zzparent" {
		t.Fatalf("declaredExternalCommandIdentities nested entry = %q, %v; want parent zzparent", p, ok)
	}
	top, table := collectExternalCommandPlugins()
	d, ok := table["zzprescancmd"]
	if !ok {
		t.Fatal("collectExternalCommandPlugins built no dispatch entry for the prescanned word")
	}
	if d.word != "zzprescancmd" {
		t.Fatalf("top-level dispatch entry = %+v, want word zzprescancmd", d)
	}
	if d.holder == nil {
		t.Fatal("top-level dispatch entry has no grammar holder")
	}
	if len(top) != len(table) {
		t.Fatalf("collectExternalCommandPlugins built %d top-level holders for %d dispatch entries; every entry is top-level", len(top), len(table))
	}
	for _, key := range []string{"zznestedcmd", "zzparent zznestedcmd"} {
		if _, ok := table[key]; ok {
			t.Fatalf("dispatch table holds %q; a capability naming a parent must get no entry", key)
		}
	}
}

// TestResolveCommandPluginBinary_Baked proves dispatch resolves a command word to its BAKED
// provider binary directly (the deployed-container path: discoverBakedPluginWords mapped the
// word → binary from the `.providers` manifest, so no project scan is needed). This is the
// path `charly mcp serve` takes inside the charly-mcp service container.
func TestResolveCommandPluginBinary_Baked(t *testing.T) {
	const word = "zzbakedcmd"
	bakedPluginBinaries[providerKey(ClassCommand, word, "")] = "/usr/lib/charly/plugins/" + word
	defer delete(bakedPluginBinaries, providerKey(ClassCommand, word, ""))

	bin, err := resolveCommandPluginBinary(context.Background(), word)
	if err != nil {
		t.Fatalf("resolveCommandPluginBinary (baked): %v", err)
	}
	if want := "/usr/lib/charly/plugins/" + word; bin != want {
		t.Fatalf("resolveCommandPluginBinary = %q, want the baked binary %q", bin, want)
	}
}

// TestScanDirFlag covers the pre-parse -C/--dir project-dir scan (both spaced and = forms).
func TestScanDirFlag(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"charly", "examplecommand"}, ""},
		{[]string{"charly", "-C", "/p", "examplecommand"}, "/p"},
		{[]string{"charly", "--dir", "/q", "x"}, "/q"},
		{[]string{"charly", "-C=/r", "x"}, "/r"},
		{[]string{"charly", "--dir=/s", "x"}, "/s"},
		{[]string{"charly", "-C"}, ""}, // dangling flag, no value
	}
	for _, tc := range cases {
		if got := scanDirFlag(tc.args); got != tc.want {
			t.Errorf("scanDirFlag(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
