package main

// check_bed_persist_testhelper_test.go — the shared test-local READ helper for the
// deploy-state seam-driven tests (deploy_save_test.go). The WRITE-side callbacks live in
// candy/plugin-fleet's own test suite (the writer-behavior half) or are driven through the
// real production seam (deploy_dispatch_seam_test_helpers_test.go's
// testDispatchLifecycleAdd/Del).
// testLoadDeployConfig is charly's own LoadUnified, the genuine
// charly-loader concern these seam-driven tests verify against, built on the local
// testProjectDeployConfig port (plugin_sidecar_test.go) rather than sdk/deploykit.ProjectDeployConfig
// — no sdk import needed.

import (
	"path/filepath"

	"github.com/opencharly/spec/spec"
)

// testLoadDeployConfig reads the per-host overlay through charly's REAL LoadUnified — the
// in-proc host read path the seam-driven deploy-state tests verify against (the temp
// XDG_CONFIG_HOME charly.yml the tests write/the seam dispatch writes).
func testLoadDeployConfig() (*spec.DeployConfig, error) {
	path, err := spec.DefaultDeployConfigPath()
	if err != nil {
		return nil, nil
	}
	uf, ok, err := LoadUnified(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !ok || uf == nil {
		return nil, nil
	}
	return testProjectDeployConfig(uf), nil
}
