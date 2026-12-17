package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// host_project.go — the project identity a core-initiated call carries in its call header
// (D-PROTO-12: the call header's project digest) and the project membership D-ROLE-7 checks for a
// relayed kind method.

// projectDigestForDir is the digest of the project's root document (charly.yml), the one
// file every project load reads first. A missing or unreadable root document yields "".
func projectDigestForDir(dir string) string {
	if dir == "" {
		dir = "."
	}
	data, err := os.ReadFile(filepath.Join(dir, "charly.yml"))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func setActiveProjectDigest(digest string) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	activeProjectDigest = digest
}

func currentProjectDigest() string {
	hostAuthMu.RLock()
	digest := activeProjectDigest
	hostAuthMu.RUnlock()
	if digest != "" {
		return digest
	}
	if wd, err := os.Getwd(); err == nil {
		return projectDigestForDir(wd)
	}
	return ""
}
