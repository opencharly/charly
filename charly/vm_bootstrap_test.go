package main

import (
	"os"
	"strings"
	"testing"
)

// TestBootstrapTarsPreserveFileCaps guards file capabilities: GNU tar's
// --xattrs default-EXCLUDES the security.* namespace on extract, which silently
// drops file capabilities (security.capability). A bootstrap rootfs that loses
// the cap_setuid on /usr/bin/newuidmap (and cap_setgid on newgidmap) leaves
// rootless podman broken in the guest: its `podman load` cannot map namespaces. Every bootstrap tar
// that round-trips a rootfs MUST carry --xattrs-include so security.* survives.
//
// It scans the create side, in the build vocabulary charly.yml of this directory.
func TestBootstrapTarsPreserveFileCaps(t *testing.T) {
	// Every `tar … --xattrs` line in the bootstrap builders must also carry
	// --xattrs-include. The scan reads each line of charly.yml, so it finds the tar of every builder.
	data, err := os.ReadFile("charly.yml")
	if err != nil {
		t.Fatalf("reading charly.yml: %v", err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "tar ") && strings.Contains(line, "--xattrs") &&
			!strings.Contains(line, "--xattrs-include") {
			t.Errorf("charly.yml line %d: `tar --xattrs` without --xattrs-include drops "+
				"file capabilities (security.capability): %s", i+1, strings.TrimSpace(line))
		}
	}
}
