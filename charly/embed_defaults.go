package main

import (
	_ "embed"
)

// embeddedCharlyDefaults is the binary's DEFAULT config, compiled into the charly
// CLI. It is a complete UNIFIED NODE-FORM charly config carrying the default build
// vocabulary (resource / builder / distro / init) AND the default sidecar-template
// library, authored in the SAME node-form (`<name>: {<discriminator>: …}`) every
// project charly.yml uses. A project needs to ship NONE of it: the binary fills any
// vocabulary or sidecar the project did not declare (project-wins), and a project
// EXTENDS or OVERRIDES it by declaring its own node entries.
//
//go:embed charly.yml
var embeddedCharlyDefaults []byte
