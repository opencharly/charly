package main

import (
	"github.com/opencharly/spec/spec"
)

// testResolvedBox returns a ResolvedBox suitable for feeding the
// task emitters. Uses fedora (rpm) by default with UID/GID 1000.
func testResolvedBox() *spec.BuildResolvedBox {
	return &spec.BuildResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "test-img", User: "user", UID: 1000, GID: 1000, Home: "/home/user", Pkg: "rpm", BuildFormats: []string{"rpm"}, Tags: []string{"all", "rpm"}}, DistroDef: testDistroDef("fedora")}
}
