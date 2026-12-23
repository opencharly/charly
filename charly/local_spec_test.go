package main

import (
	"slices"
	"testing"

	"github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// TestVmSshAlias confirms the deterministic alias derivation.
func TestVmSshAlias(t *testing.T) {
	if got := spec.VmSshAlias("arch-vm"); got != "charly-arch-vm" {
		t.Errorf("VmSshAlias(arch-vm) = %q, want charly-arch-vm", got)
	}
	if got := spec.VmSshAlias("k3s-vm"); got != "charly-k3s-vm" {
		t.Errorf("VmSshAlias(k3s-vm) = %q, want charly-k3s-vm", got)
	}
}

// TestSshExecutor_NoCredentials confirms that SSHExecutor's argv
// contains zero credential overrides — no -i, no StrictHostKeyChecking,
// no UserKnownHostsFile. ssh(1) reads ~/.ssh/config + ssh-agent.
func TestSshExecutor_NoCredentials(t *testing.T) {
	e := &exec.SSHExecutor{Host: "charly-arch-vm"}
	args := e.SSHBaseArgs()
	for _, a := range args {
		if a == "-i" {
			t.Errorf("unexpected -i flag in sshBaseArgs: %v", args)
		}
		if containsStr(a, "StrictHostKeyChecking") {
			t.Errorf("unexpected StrictHostKeyChecking in sshBaseArgs: %v", args)
		}
		if containsStr(a, "UserKnownHostsFile") {
			t.Errorf("unexpected UserKnownHostsFile in sshBaseArgs: %v", args)
		}
	}
	// And the destination must be the bare alias when User+Port are unset.
	if got := args[len(args)-1]; got != "charly-arch-vm" {
		t.Errorf("destination = %q, want charly-arch-vm", got)
	}
}

// TestSshExecutor_WithUserPortArgs confirms the argv when caller
// pre-parsed user/port from a destination string.
func TestSshExecutor_WithUserPortArgs(t *testing.T) {
	e := &exec.SSHExecutor{
		User: "ubuntu",
		Host: "ci-runner-3.lan",
		Port: 2222,
		Args: []string{"-o", "ProxyJump=bastion"},
	}
	args := e.SSHBaseArgs()
	wantParts := []string{"-p", "2222", "-o", "ProxyJump=bastion", "ubuntu@ci-runner-3.lan"}
	for _, want := range wantParts {
		found := slices.Contains(args, want)
		if !found {
			t.Errorf("missing %q in argv: %v", want, args)
		}
	}
	for _, a := range args {
		if a == "-i" {
			t.Errorf("unexpected -i flag: %v", args)
		}
	}
}

// containsStr is a local helper to avoid colliding with the existing
// `contains` helper in registry.go.
func containsStr(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
