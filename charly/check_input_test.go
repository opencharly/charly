package main

import (
	"testing"
	"time"

	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// TestBuildCheckInput pins the #CheckInput envelope core builds for a verb's check row: the
// step's input as config, the venue projected from the live executor, the phase the step observes,
// the os words and the dial ceiling (D-VERB-9, D-ROLE-5).
func TestBuildCheckInput(t *testing.T) {
	cc := &hostCheckCarrier{
		execFn:      func() spec.DeployExecutor { return specexec.ShellExecutor{} },
		distros:     []string{"fedora:43", "fedora"},
		dialTimeout: 3 * time.Second,
	}
	step := &spec.Step{Check: "check it", Verb: "probe", Input: map[string]any{"key": "value"}, RunAs: "nobody"}
	in := buildCheckInput(cc, step)

	if in.Config["key"] != "value" {
		t.Errorf("Config = %v, want key=value", in.Config)
	}
	if in.Run_as != "nobody" {
		t.Errorf("Run_as = %q, want nobody", in.Run_as)
	}
	if in.Phase != "artifact" {
		t.Errorf("Phase = %q, want artifact (D-VERB-7 default for a non-protocol check)", in.Phase)
	}
	if len(in.Os) != 2 || in.Os[0] != "fedora:43" {
		t.Errorf("Os = %v, want distros most-specific-first", in.Os)
	}
	if in.Dial_timeout != "3s" {
		t.Errorf("Dial_timeout = %q, want 3s", in.Dial_timeout)
	}
	if _, ok := in.Venue["shell"]; !ok {
		t.Errorf("Venue = %v, want the shell arm for the host executor", in.Venue)
	}
	if acc, ok := in.Venue["access"].([]any); !ok || len(acc) != 1 || acc[0] != "exec" {
		t.Errorf("Venue access = %v, want [exec]", in.Venue["access"])
	}

	step.Phase = "deployment"
	if got := buildCheckInput(cc, step).Phase; got != "deployment" {
		t.Errorf("explicit Phase = %q, want deployment", got)
	}
}

// TestVenueOutputFor pins the descriptor → #VenueOutput projection for the ssh arm.
func TestVenueOutputFor(t *testing.T) {
	v := venueOutputFor(&specexec.SSHExecutor{User: "root", Host: "10.0.0.5", Port: 2222})
	ssh, ok := v["ssh"].(map[string]any)
	if !ok {
		t.Fatalf("Venue = %v, want the ssh arm", v)
	}
	if ssh["host"] != "10.0.0.5" || ssh["port"] != 2222 || ssh["user"] != "root" {
		t.Errorf("ssh arm = %v, want host=10.0.0.5 port=2222 user=root", ssh)
	}
	if v := venueOutputFor(nil); v["shell"] == nil {
		t.Errorf("nil executor Venue = %v, want the shell arm", v)
	}
}
