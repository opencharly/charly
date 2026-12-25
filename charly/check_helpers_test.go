package main

import (
	"github.com/opencharly/spec/spec"
)

// cmdOp builds the signed native run arm for command fixtures.
func cmdOp(command string) spec.Step {
	return spec.Step{Run: "run command", Command: command}
}

func cmdOpP(command string) *spec.Step {
	step := cmdOp(command)
	return &step
}
