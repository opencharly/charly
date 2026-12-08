package main

// validate_check_test.go — the validateOps coverage (multi-verb, runtime-var-in-build-context,
// the mcp/record/spice/libvirt "clean" fixtures, and the kube lowercase-${} guard) lives with the
// Op-level plan validator in candy/plugin-box: it is re-expressed as on-disk fixtures
// driven through the real `charly box validate` gate in validate_fixture_test.go (TestValidateOps_*),
// and the mcp/record/spice/libvirt method-enum rejections are CUE-enforced (cue_tighten_test.go).
// There are no `opsCandy` / `runValidateOps` synthetic helpers.
