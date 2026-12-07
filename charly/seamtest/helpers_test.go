package seamtest

import (
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

// testCandy wraps a CandyModel + CandyView into a spec.CandyReader fixture.
func testCandy(name string, m spec.CandyModel, v spec.CandyView) spec.CandyReader {
	m.Name = name
	v.Name = name
	return deploykit.NewSpecCandyModel(m, v)
}

// testServiceImg builds the resolved image fixture the compiler keys on.
func testServiceImg(distro ...string) *deploykit.ResolvedBox {
	return &deploykit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "svc", Home: "/home/u", Distro: distro}}
}
