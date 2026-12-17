package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestCheckResultFromVerbReplyCarriesTheCapturedValue(t *testing.T) {
	raw, err := json.Marshal(spec.CheckOutput{ExitStatus: 0, Observed: spec.Opaque{"bytes": 67, "path": "/tmp/screencap.png"}})
	if err != nil {
		t.Fatal(err)
	}
	got := checkResultFromVerbReply("wl", raw)
	if got.Status != spec.StatusPass || got.Verb != "wl" || got.Message != "" {
		t.Fatalf("observation returned unexpected verdict: %#v", got)
	}
	var probe struct {
		Bytes int    `json:"bytes"`
		Path  string `json:"path"`
	}
	if err = json.Unmarshal([]byte(got.CapturedValue), &probe); err != nil || probe.Bytes != 67 || probe.Path != "/tmp/screencap.png" {
		t.Fatalf("structured observation lost: %#v (%v)", got, err)
	}
}

func TestCheckResultFromVerbReplyWithoutCaptureIsUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name, raw, message string
		status             spec.Status
	}{
		{"pass", `{"exit_status":0}`, "", spec.StatusPass},
		{"fail", `{"exit_status":7,"stderr":"message for fail"}`, "message for fail", spec.StatusFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkResultFromVerbReply("probe", json.RawMessage(tc.raw))
			if got.Status != tc.status || got.Verb != "probe" || got.Message != tc.message || got.CapturedValue != "" {
				t.Fatalf("unexpected verdict: %#v", got)
			}
		})
	}
}

func TestCheckResultFromVerbReplyMalformedIsAVerbNamingFail(t *testing.T) {
	for _, raw := range []string{"not json", `{"exit_status":"maybe"}`} {
		got := checkResultFromVerbReply("kube", json.RawMessage(raw))
		if got.Status != spec.StatusFail || !strings.Contains(got.Message, `verb "kube"`) || got.CapturedValue != "" {
			t.Fatalf("corrupt observation became a verdict: %#v", got)
		}
	}
}
