package main

import (
	"testing"

	"github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// These tests pin the target-dispatch unification for local deploys: every
// surface that picks an executor for a `target: local` deployment now routes
// through ONE selection (rootExecutorForDeployNode) and ONE chain case (the
// `local` arm of AppendHopForFlatPath), instead of assuming a container. Each
// test FAILS against the pre-cutover code (no helper; no `local` chain case).
// The THIRD historical test in this file, TestResolveScoringChain_Local (pinning the AI
// harness's scoring-chain resolver not fabricating an charly-<pod> container for a local
// target), moved to candy/plugin-check/score_live_test.go's TestPluginResolveScoringChain_Local
// (K1-unblock wave arm 3 — the scoring-chain resolver itself moved plugin-side).

func TestRootExecutorForDeployNode(t *testing.T) {
	// nil node → host shell.
	if e, err := exec.RootExecutorForDeployNode(nil); err != nil {
		t.Fatalf("nil node: %v", err)
	} else if _, ok := e.(exec.ShellExecutor); !ok {
		t.Errorf("nil node → %T, want ShellExecutor", e)
	}

	// host: "" and host: "local" → host shell.
	for _, host := range []string{"", "local"} {
		e, err := exec.RootExecutorForDeployNode(&spec.DeployNode{Target: "local", Host: host})
		if err != nil {
			t.Fatalf("host=%q: %v", host, err)
		}
		if _, ok := e.(exec.ShellExecutor); !ok {
			t.Errorf("host=%q → %T, want ShellExecutor", host, e)
		}
	}

	// host: "user@box" → SSH with the inline user.
	e, err := exec.RootExecutorForDeployNode(&spec.DeployNode{Target: "local", Host: "alice@box"})
	if err != nil {
		t.Fatalf("user@box: %v", err)
	}
	ssh, ok := e.(*exec.SSHExecutor)
	if !ok {
		t.Fatalf("user@box → %T, want *SSHExecutor", e)
	}
	if ssh.User != "alice" || ssh.Host != "box" {
		t.Errorf("user@box → User=%q Host=%q, want alice/box", ssh.User, ssh.Host)
	}

	// host: "box" + user: "u" → SSH with the node.User (Ansible-style override).
	e, err = exec.RootExecutorForDeployNode(&spec.DeployNode{Target: "local", Host: "box", User: "u"})
	if err != nil {
		t.Fatalf("box+user: %v", err)
	}
	ssh, ok = e.(*exec.SSHExecutor)
	if !ok {
		t.Fatalf("box+user → %T, want *SSHExecutor", e)
	}
	if ssh.User != "u" || ssh.Host != "box" {
		t.Errorf("box+user → User=%q Host=%q, want u/box", ssh.User, ssh.Host)
	}
}
