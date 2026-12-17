package main

import (
	"net/http"
	"time"

	"github.com/opencharly/spec/spec"
)

// hostVerbResolverFor builds a *hostVerbResolver over a directly-constructed hostCheckCarrier
// (the SAME struct-literal shape production fills from a wire snapshot in
// plugin_dispatch_reverse.go — no kit.Runner involved) with the given venue executor + mode (+
// optional distro tags) — the in-proc host CheckContext / verb-dispatch source a compiled-in
// kit verb's RunVerb and the host provision/plugin helpers consume. dialTimeout/httpBase mirror
// kit.NewRunner's own zero-value defaults (3s / 10s) so fixture behavior stays unchanged.
func hostVerbResolverFor(exec spec.DeployExecutor, mode spec.CheckRunMode) *hostVerbResolver {
	return &hostVerbResolver{cc: &hostCheckCarrier{
		execFn:      func() spec.DeployExecutor { return exec },
		mode:        mode,
		dialTimeout: 3 * time.Second,
		httpBase:    &http.Client{Timeout: 10 * time.Second},
	}}
}

// testdataDir is the project directory used by test fixtures. Tests read
// build config via LoadBuildConfigForBox(testdataDir) which goes through
// the unified loader (charly.yml + includes).
const testdataDir = "testdata"

// cmdOp builds the signed native run arm for command fixtures.
func cmdOp(command string) spec.Step {
	return spec.Step{Run: "run command", Command: command}
}

func cmdOpP(command string) *spec.Step {
	step := cmdOp(command)
	return &step
}

// testDistroConfig returns the default DistroConfig from testdata fixtures for tests.
func testDistroConfig() *spec.DistroConfig {
	distroCfg, _, _, err := LoadBuildConfigForBox(testdataDir)
	if err != nil {
		panic("failed to load distro config from testdata: " + err.Error())
	}
	return distroCfg
}

// testDistroDef returns the resolved DistroDef for the given distro tags.
func testDistroDef(tags ...string) *spec.ResolvedDistro {
	dc := testDistroConfig()
	return dc.ResolveDistro(tags)
}

// testBuilderCfg returns the default BuilderConfig from testdata fixtures for tests.
func testBuilderCfg() *spec.BuilderConfig {
	_, builderCfg, _, err := LoadBuildConfigForBox(testdataDir)
	if err != nil {
		panic("failed to load builder config from testdata: " + err.Error())
	}
	return builderCfg
}
