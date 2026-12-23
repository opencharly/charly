package main

// resetDeclaredPrescanRegistries clears the process-global prescan registries so a test that
// READS them via the wrong-kind-child gate (externalKindMayNestMembers → isDeclaredExternalKind)
// starts from a clean slate, isolated from a prior test's LoadUnified that left a kind declared.
// Production never accumulates — each `charly` process (and each `charly mcp serve` tool-call
// fork) loads exactly one project into a fresh process — so this isolation is a test-only concern.
// (Relocated here from the deleted bridge test file node_childform_test.go, parser
// consolidation F2.1.)
func resetDeclaredPrescanRegistries() {
	declaredDeployMu.Lock()
	declaredDeploySubstrate = map[string]bool{}
	declaredExternalCommand = map[string]string{}
	declaredKind = map[string]bool{}
	declaredKindAttempted = map[kindConnectAttempt]bool{}
	declaredDeployMu.Unlock()
}
