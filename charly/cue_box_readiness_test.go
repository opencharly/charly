package main

import "testing"

// TestBoxCUESchema_Readiness: the readiness of a box is closed, and its values are durations.
func TestBoxCUESchema_Readiness(t *testing.T) {
	// A minimal box names its starting point so the readiness block is the ONLY variable
	// across these cases.
	const head = "description: testbox\nfrom: fedora\n"

	// ACCEPT: a fully-populated, valid readiness block. FAILS without #Readiness.
	valid := head + "readiness:\n" +
		"  poll_interval_local: 250ms\n" +
		"  poll_interval_remote: 3s\n" +
		"  poll_interval_heavy: 15s\n" +
		"  per_attempt: 2m\n" +
		"  no_progress: 90s\n" +
		"  absolute_cap: 30m\n" +
		"  stop_grace: 3m\n"
	if err := validateEntity(t, "#Box", valid); err != nil {
		t.Fatalf("a valid readiness block must be ACCEPTED, got: %v", err)
	}

	// REJECT cases — the schema field has teeth.
	reject := []struct {
		name string
		yaml string
	}{
		{"typo'd readiness sub-key (closedness)", head + "readiness:\n  no_progres: 90s\n"},
		{"non-duration value (#Duration regex)", head + "readiness:\n  no_progress: ninety\n"},
		{"readiness is not a scalar", head + "readiness: 5m\n"},
	}
	for _, tc := range reject {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateEntity(t, "#Box", tc.yaml); err == nil {
				t.Errorf("expected CUE to REJECT %q, but it passed", tc.name)
			}
		})
	}
}
