package main

import (
	"testing"
)

// TestCompileLocalPkgStep / TestBuildDeployPlanLocalPkgOrdering live in
// candy/plugin-fleet — they assert
// deploykit.CompileLocalPkgStep/BuildDeployPlan directly, zero charly dep.

// TestLocalPkgDef_RoundTripFromBuildYML: pac, rpm and deb each have a complete local_pkg, also for the distros
// that inherit them.
func TestLocalPkgDef_RoundTripFromBuildYML(t *testing.T) {
	dc, _ := buildVocabulary(t)
	check := func(distro, format string) {
		d := dc.ResolveDistro([]string{distro})
		if d == nil {
			t.Fatalf("%s distro not found in charly.yml", distro)
		}
		fmtName, lp := d.LocalPkgFormat(format)
		if fmtName != format || lp == nil {
			t.Fatalf("%s %s format has no local_pkg block: fmt=%q lp=%#v", distro, format, fmtName, lp)
		}
		if lp.InstallTemplate == "" || lp.Probe == "" || lp.DownloadTemplate == "" {
			t.Errorf("charly.yml %s.%s.local_pkg is incomplete: %#v", distro, format, lp)
		}
	}
	check("arch", "pac")
	check("fedora", "rpm")
	check("debian", "deb")
	// cachyos inherits arch's pac format; ubuntu inherits debian's deb format.
	if cachy := dc.ResolveDistro([]string{"cachyos"}); cachy != nil {
		if _, clp := cachy.LocalPkgFormat("pac"); clp == nil {
			t.Error("cachyos (inherits arch) should resolve the pac local_pkg block")
		}
	}
	if ub := dc.ResolveDistro([]string{"ubuntu"}); ub != nil {
		if _, ulp := ub.LocalPkgFormat("deb"); ulp == nil {
			t.Error("ubuntu (inherits debian) should resolve the deb local_pkg block")
		}
	}
}
