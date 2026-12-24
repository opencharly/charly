package main

import (
	_ "embed"
)

// embeddedCharlyDefaults is the charly.yml of this directory. This binary reads its `providers:` list alone
// (registry_bootstrap.go).
//
//go:embed charly.yml
var embeddedCharlyDefaults []byte
