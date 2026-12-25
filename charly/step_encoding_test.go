package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestStepEncodesItsVerbAsOneKey: a step carries its input under the word of its verb, and is read back from there.
func TestStepEncodesItsVerbAsOneKey(t *testing.T) {
	for _, word := range []string{"cdp", "wl", "dbus", "vnc", "record", "spice", "libvirt"} {
		input := map[string]any{"method": "status"}
		wire, err := json.Marshal(spec.Step{Check: "observe " + word, Phase: "deployment", Verb: word, Input: input})
		if err != nil {
			t.Fatal(err)
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(wire, &row); err != nil {
			t.Fatal(err)
		}
		if row[word] == nil || row["plugin"] != nil || row["plugin_input"] != nil {
			t.Errorf("%s is not one key of the step: %s", word, wire)
		}
		var step spec.Step
		if err := json.Unmarshal(wire, &step); err != nil {
			t.Fatal(err)
		}
		if step.Verb != word || step.CheckPhase() != "deployment" || !reflect.DeepEqual(step.Input, input) {
			t.Errorf("%s was not read back: %+v", word, step)
		}
	}
}
