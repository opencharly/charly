package main

import (
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// check_input.go — the construction of the `check` row's input (#CheckInput, DESIGN D-VERB-9,
// D-ROLE-5): core resolves the venue, the phase, the observed os words and the dial ceiling, and
// applies the step's modifiers and matchers itself. A plugin never builds this envelope.

// buildCheckInput builds the #CheckInput envelope for step against the live check carrier cc.
func buildCheckInput(cc *hostCheckCarrier, step *spec.Step) spec.CheckInput {
	ci := spec.CheckInput{
		Config: spec.Opaque{},
		Venue:  venueOutputFor(cc.Exec()),
		Phase:  step.CheckPhase(),
	}
	if m, ok := step.Input.(map[string]any); ok {
		ci.Config = m
	}
	if step.RunAs != "" {
		ci.Run_as = spec.Name(step.RunAs)
	}
	if cc != nil {
		for _, d := range cc.Distros() {
			ci.Os = append(ci.Os, spec.Name(d))
		}
		if dt := cc.DialTimeout(); dt > 0 {
			ci.Dial_timeout = dt.String()
		}
	}
	return ci
}

// venueOutputFor projects a live venue executor into the resolved #VenueOutput arm the check row
// takes: the descriptor's kind selects the arm (shell / ssh / container), and the venue serves
// `exec`. A nil executor is the host shell venue.
func venueOutputFor(de spec.DeployExecutor) spec.VenueOutput {
	access := []any{"exec"}
	if de == nil {
		return spec.VenueOutput{"shell": map[string]any{}, "access": access}
	}
	d := specexec.DescriptorFromExecutor(de)
	switch d.Kind {
	case "ssh":
		arm := map[string]any{"host": d.Host, "port": d.Port}
		if d.User != "" {
			arm["user"] = d.User
		}
		return spec.VenueOutput{"ssh": arm, "access": access}
	case "container":
		driver := d.Engine
		if driver == "" {
			driver = "podman"
		}
		return spec.VenueOutput{"container": map[string]any{"driver": driver, "name": d.ContainerName}, "access": access}
	}
	return spec.VenueOutput{"shell": map[string]any{}, "access": access}
}
