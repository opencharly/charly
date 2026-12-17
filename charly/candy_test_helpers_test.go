package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/opencharly/spec/spec"
)

// candy_test_helpers_test.go — the shared spec.CandyReader test-fixture constructor. Every test
// in this package builds a candy fixture as a (spec.CandyModel,
// spec.CandyView) pair — the SAME split the real scan pipeline produces (CandyModel =
// the build-plan/package/env half, CandyView = the identity/graph half) — and wraps it via
// testCandy.
//
// testCandy builds the reader itself: the reader interface (deploykit.CandyModel) is a plain
// alias of spec.CandyReader, and every field/method it reads is spec-native (CandyModel/CandyView
// are CUE-generated to match the interface exactly) — so this file carries the constructor body
// verbatim field-for-field over spec types only (no sdk import). One copy per module is the
// established pattern (each plugin candy module already carries its own testCandy —
// candy/plugin-loader, candy/plugin-fleet — R3 holds per-module, not globally, since
// Go modules cannot share _test.go files).
type testCandyReader struct {
	m  spec.CandyModel
	v  spec.CandyView
	sd string
}

// testCandy wraps a CandyModel + CandyView into a spec.CandyReader fixture, stamping name onto
// BOTH views (GetName()/GetSourceDir() read CandyModel; identity/graph fields like Remote/RepoPath
// read CandyView, so both need the same Name for a fixture that behaves consistently regardless of
// which accessor a test path happens to call).
func testCandy(name string, m spec.CandyModel, v spec.CandyView) spec.CandyReader {
	m.Name = name
	v.Name = name
	return &testCandyReader{m: m, v: v, sd: m.SourceDir}
}

func (a *testCandyReader) GetName() string      { return a.m.Name }
func (a *testCandyReader) GetSourceDir() string { return a.sd }
func (a *testCandyReader) GetVersion() string   { return a.m.Version }
func (a *testCandyReader) Reboot() bool         { return a.m.Reboot }
func (a *testCandyReader) GetRemote() bool      { return a.v.Remote }
func (a *testCandyReader) GetRepoPath() string  { return a.v.RepoPath }

func (a *testCandyReader) Vars() map[string]string    { return a.m.Vars }
func (a *testCandyReader) Steps() []spec.Step         { return a.m.Step }
func (a *testCandyReader) TopPackages() []string      { return a.m.TopPackages }
func (a *testCandyReader) ServiceFiles() []string     { return a.m.ServiceFiles }
func (a *testCandyReader) File() map[string]spec.File { return a.m.File }

// decodeRawSlice / decodeRawPtr decode the RawBody sub-shapes back into the spec types a reader
// returns. The spec's authored-def extraction left CandyView/CandyModel fields as opaque json
// (`RawBody = json.RawMessage`); its own candy_reader.go says a reader "decodes a body that has
// already been validated, so the resolved form is what it needs". Best-effort: a fixture that
// cannot decode yields nil, exactly what the same fixture yielded before the refactor.
func decodeRawSlice[T any](raw spec.RawBody) []T {
	if len(raw) == 0 {
		return nil
	}
	var out []T
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func decodeRawMap[T any](raw spec.RawBody) map[string]T {
	if len(raw) == 0 {
		return nil
	}
	var out map[string]T
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}
func decodeRawPtr[T any](raw spec.RawBody) *T {
	if len(raw) == 0 {
		return nil
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return &out
}

// rawTemplateMap marshals a typed substrate-template map into the opaque
// map[string]json.RawMessage the loader stores after the Cutover I de-type.
// (Relocated here from a retired loader test after the device-substrate removal;
// refs_test.go still seeds a local template.)
func rawTemplateMap[T any](m map[string]*T) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		b, _ := json.Marshal(v)
		out[k] = b
	}
	return out
}

func (a *testCandyReader) RunOps() []spec.Step { return a.m.RunOps }
func (a *testCandyReader) HasTasks() bool      { return len(a.m.RunOps) > 0 }
func (a *testCandyReader) HasExtract() bool {
	return len(decodeRawSlice[spec.CandyExtract](a.m.Extract)) > 0
}
func (a *testCandyReader) Extract() []spec.CandyExtract {
	return decodeRawSlice[spec.CandyExtract](a.m.Extract)
}
func (a *testCandyReader) HasData() bool {
	return len(decodeRawSlice[spec.CandyData](a.m.Data)) > 0
}
func (a *testCandyReader) Data() []spec.CandyData { return decodeRawSlice[spec.CandyData](a.m.Data) }

func (a *testCandyReader) Packaging() *spec.Packaging { return a.m.Packaging }
func (a *testCandyReader) TagSection(tag string) *spec.TagPkgConfig {
	if s, ok := a.m.TagSections[tag]; ok {
		return &s
	}
	return nil
}
func (a *testCandyReader) HasEnv() bool                        { return a.m.Env != nil }
func (a *testCandyReader) EnvConfig() (*spec.EnvConfig, error) { return a.m.Env, nil }
func (a *testCandyReader) HasRoute() bool                      { return a.m.Route != nil }
func (a *testCandyReader) Route() (*spec.RouteConfig, error)   { return a.m.Route, nil }
func (a *testCandyReader) Shell() *spec.Shell                  { return a.m.Shell }
func (a *testCandyReader) Service() map[string]spec.Service {
	return decodeRawMap[spec.Service](a.m.Service)
}

func (a *testCandyReader) GetIncludedCandy() []spec.CandyRefEntry {
	return testWrapCandyRefs(a.v.IncludedCandy)
}
func (a *testCandyReader) GetRequire() []spec.CandyRefEntry { return testWrapCandyRefs(a.v.Require) }
func (a *testCandyReader) GetBakePlugin() []spec.CandyRefEntry {
	return testWrapCandyRefs(a.m.BakePlugin)
}

// testWrapCandyRefs wraps the bare-string wire form (spec.CandyRef = string) into the runtime
// spec.CandyRefEntry model — the same wrapping specCandyAdapter's specRefsToDk did.
func testWrapCandyRefs(in []spec.CandyRef) []spec.CandyRefEntry {
	if len(in) == 0 {
		return nil
	}
	out := make([]spec.CandyRefEntry, len(in))
	for i, r := range in {
		out[i] = spec.CandyRefEntry{Raw: r}
	}
	return out
}

func (a *testCandyReader) HasFile(filename string) bool { return a.fileExists(filename) }
func (a *testCandyReader) GetHasPackageJson() bool      { return a.fileExists("package.json") }
func (a *testCandyReader) GetHasCargoToml() bool        { return a.fileExists("Cargo.toml") }
func (a *testCandyReader) GetHasPixiLock() bool         { return a.fileExists("pixi.lock") }
func (a *testCandyReader) PixiManifest() string {
	for _, f := range []string{"pixi.toml", "pyproject.toml", "environment.yml"} {
		if a.fileExists(f) {
			return f
		}
	}
	return ""
}
func (a *testCandyReader) fileExists(name string) bool {
	if a.sd == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(a.sd, name))
	return err == nil
}

func (a *testCandyReader) HasFormatPackages() bool {
	return len(a.m.TagSections) > 0 || len(a.m.TopPackages) > 0
}
func (a *testCandyReader) HasContent() bool             { return a.m.HasContent }
func (a *testCandyReader) HasInstallFiles() bool        { return a.m.HasInstallFiles }
func (a *testCandyReader) HasInit(initName string) bool { return a.v.InitSystems[initName] }
func (a *testCandyReader) GetExternalBuilder() string   { return a.m.ExternalBuilder }
func (a *testCandyReader) GetStatus() string            { return a.v.Status }
func (a *testCandyReader) GetDescription() string       { return a.v.Description }
func (a *testCandyReader) GetSubPathPrefix() string     { return a.v.SubPathPrefix }

func (a *testCandyReader) Security() *spec.Security { return a.m.Security }
func (a *testCandyReader) Hooks() *spec.CandyHook {
	return decodeRawPtr[spec.CandyHook](a.m.Hook)
}
func (a *testCandyReader) EnvRequire() []spec.EnvDependency    { return a.m.EnvRequire }
func (a *testCandyReader) EnvAccept() []spec.EnvDependency     { return a.m.EnvAccept }
func (a *testCandyReader) SecretRequire() []spec.EnvDependency { return a.m.SecretRequire }
func (a *testCandyReader) SecretAccept() []spec.EnvDependency  { return a.m.SecretAccept }
func (a *testCandyReader) MCPRequire() []spec.EnvDependency    { return a.m.MCPRequire }
func (a *testCandyReader) MCPAccept() []spec.EnvDependency     { return a.m.MCPAccept }

func (a *testCandyReader) Alias() []spec.ResolvedCandyAlias {
	return decodeRawSlice[spec.ResolvedCandyAlias](a.v.Aliases)
}
func (a *testCandyReader) HasAliases() bool {
	return len(decodeRawSlice[spec.ResolvedCandyAlias](a.v.Aliases)) > 0
}
func (a *testCandyReader) Mounts() []spec.ResolvedCandyMount {
	m := decodeRawMap[spec.ResolvedCandyMount](a.v.Volumes)
	out := make([]spec.ResolvedCandyMount, 0, len(m))
	for name, mp := range m {
		mp.Name = name
		out = append(out, mp)
	}
	return out
}
func (a *testCandyReader) HasMounts() bool {
	return len(decodeRawMap[spec.ResolvedCandyMount](a.v.Volumes)) > 0
}
func (a *testCandyReader) EnvProvides() map[string]string     { return a.v.EnvProvides }
func (a *testCandyReader) MCPProvide() []spec.CandyMCPProvide { return a.v.MCPProvide }
func (a *testCandyReader) Artifact() []spec.CandyArtifact {
	return decodeRawSlice[spec.CandyArtifact](a.m.Artifact)
}
func (a *testCandyReader) Capabilities() *spec.CandyCapability { return a.m.Capability }
func (a *testCandyReader) RequiresCapabilities() []string      { return a.m.RequiresCapability }
func (a *testCandyReader) Engine() string                      { return a.m.Engine }
func (a *testCandyReader) Secret() []spec.CandySecret          { return a.m.Secret }
func (a *testCandyReader) Endpoint() map[string]spec.Endpoint  { return a.m.Endpoint }
func (a *testCandyReader) HasEnvAccepts() bool                 { return len(a.m.EnvAccept) > 0 }
func (a *testCandyReader) HasEnvProvides() bool                { return len(a.v.EnvProvides) > 0 }
func (a *testCandyReader) HasEnvRequires() bool                { return len(a.m.EnvRequire) > 0 }
func (a *testCandyReader) HasMCPAccepts() bool                 { return len(a.m.MCPAccept) > 0 }
func (a *testCandyReader) HasMCPProvides() bool                { return len(a.v.MCPProvide) > 0 }
func (a *testCandyReader) HasMCPRequires() bool                { return len(a.m.MCPRequire) > 0 }
func (a *testCandyReader) HasSecretAccepts() bool              { return len(a.m.SecretAccept) > 0 }
func (a *testCandyReader) HasSecretRequires() bool             { return len(a.m.SecretRequire) > 0 }

func (a *testCandyReader) IsPluginCandy() bool          { return a.v.IsPlugin }
func (a *testCandyReader) GetPluginSource() string      { return a.v.PluginSource }
func (a *testCandyReader) GetPluginProviders() []string { return a.v.PluginProviders }
func (a *testCandyReader) GetPluginRequires() []spec.PluginRequirement {
	return a.v.PluginRequires
}

// RawCandy exposes the underlying model/view pair, mirroring deploykit.specCandyAdapter's escape
// hatch so tests exercise recordPluginCandyAPIs against the real concrete shape.
func (a *testCandyReader) RawCandy() (spec.CandyModel, spec.CandyView) { return a.m, a.v }

func (a *testCandyReader) AgentProvide() []spec.AgentRuntimeCapability { return a.v.AgentProvide }
func (a *testCandyReader) HasAgentProvides() bool                      { return len(a.v.AgentProvide) > 0 }
func (a *testCandyReader) TerminalProfiles() map[string]spec.TerminalProfile {
	return a.v.TerminalProfiles
}

var _ spec.CandyReader = (*testCandyReader)(nil)

// testCompileServiceSteps (the deploykit.CompileServiceSteps-driving twin of testCompileOpSteps
// above) relocated to candy/plugin-fleet (#55 decoupling, Batch A) with its own copy — its
// last charly-side consumer, service_distro_filter_test.go, moved there too.
