package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

func TestCheck_Kind(t *testing.T) {
	for _, tc := range []struct{ name, raw, verb, wantErr string }{
		{"file", "check: file exists\nfile: {file: /usr/bin/redis}", "file", ""},
		{"package", "check: package installed\npackage: {package: redis}", "package", ""},
		{"service", "check: service running\nservice: {service: redis}", "service", ""},
		{"command", "check: command output\ncommand: {command: redis-cli ping}", "command", ""},
		{"registered-word-shape", "check: custom observation\nmatching: {}", "matching", ""},
		{"no intent", "file: {file: /x}", "", "exactly one"},
		{"no verb", "check: no observation", "", "exactly one verb"},
		{"two verbs", "check: two observations\nfile: {file: /x}\nport: {port: 80}", "", "exactly one verb"},
		{"two intents", "check: observation\nrun: action\ncommand: echo x", "", "exactly one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s spec.Step
			err := yaml.Unmarshal([]byte(tc.raw), &s)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("decode = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.StepKind()
			if err != nil || got != spec.KwCheck || s.Verb != tc.verb {
				t.Fatalf("kind/verb = %q/%q (%v), want check/%s", got, s.Verb, err, tc.verb)
			}
		})
	}
}

func TestCheck_UnmarshalYAMLList(t *testing.T) {
	src := `
- check: redis binary
  file: {file: /usr/bin/redis-server, exists: true, mode: "0755"}
- check: redis port
  port: {port: 6379, listening: true}
- check: redis pong
  command: {command: redis-cli ping}
  stdout: {equals: PONG}
- check: HTTP body
  http:
    http: http://127.0.0.1:8888/api
    status: 200
    body: {contains: ready}
- id: redis-responds
  check: redis from host
  phase: deployment
  on: {host: {}}
  command:
    command: redis-cli -h ${CONTAINER_IP} -p ${HOST_PORT:6379} ping
  stdout: {equals: PONG}
`
	var got []spec.Step
	if err := yaml.Unmarshal([]byte(src), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("steps=%d, want five", len(got))
	}
	assertInput := func(i int, verb string, want map[string]any) {
		t.Helper()
		if got[i].Verb != verb {
			t.Fatalf("step %d verb=%q, want %q", i, got[i].Verb, verb)
		}
		fields, ok := got[i].Input.(map[string]any)
		if !ok {
			t.Fatalf("step %d input=%T", i, got[i].Input)
		}
		for key, val := range want {
			if !reflect.DeepEqual(fields[key], val) {
				t.Errorf("step %d input.%s=%#v, want %#v", i, key, fields[key], val)
			}
		}
	}
	assertInput(0, "file", map[string]any{"file": "/usr/bin/redis-server", "exists": true, "mode": "0755"})
	assertInput(1, "port", map[string]any{"listening": true})
	assertInput(2, "command", map[string]any{"command": "redis-cli ping"})
	assertInput(3, "http", map[string]any{"http": "http://127.0.0.1:8888/api", "body": map[string]any{"contains": "ready"}})
	assertInput(4, "command", map[string]any{"command": "redis-cli -h ${CONTAINER_IP} -p ${HOST_PORT:6379} ping"})
	for _, i := range []int{2, 4} {
		if m := got[i].Stdout; m == nil || m.Op != "equals" || m.Scalar != "PONG" {
			t.Errorf("step %d stdout=%+v", i, m)
		}
	}
	if got[4].ID != "redis-responds" || got[4].Phase != "deployment" || got[4].On == nil || got[4].On.Host == nil {
		t.Fatalf("host/deployment routing or id lost: %+v", got[4])
	}
	data, err := yaml.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip []spec.Step
	if err = yaml.Unmarshal(data, &roundTrip); err != nil || !reflect.DeepEqual(got, roundTrip) {
		t.Fatalf("round trip changed the typed steps: %v\n%s", err, data)
	}
}

func TestMatcher_UnmarshalYAML(t *testing.T) {
	var w struct{ M []spec.Matcher }
	src := `
m:
  - equals: PONG
  - equals: 42
  - contains: ok
  - matches: "^[a-z]+$"
  - equals: [1, 2, 3]
`
	if err := yaml.Unmarshal([]byte(src), &w); err != nil {
		t.Fatal(err)
	}
	want := []spec.Matcher{
		{Op: "equals", Scalar: "PONG"}, {Op: "equals", Scalar: float64(42)},
		{Op: "contains", Text: "ok"}, {Op: "matches", Text: "^[a-z]+$"},
		{Op: "equals", Scalar: []any{float64(1), float64(2), float64(3)}},
	}
	if !reflect.DeepEqual(w.M, want) {
		t.Fatalf("Matchers=%#v, want %#v", w.M, want)
	}
}

func TestMatcher_RejectsMultiKey(t *testing.T) {
	var m spec.Matcher
	if err := yaml.Unmarshal([]byte("{equals: 1, contains: x}"), &m); err == nil {
		t.Fatal("multi-key matcher accepted")
	}
}

func TestMatcher_UnmarshalJSON_OneComparison(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      spec.Matcher
		rejected  bool
	}{
		{"string comparison", `{"equals":"OK"}`, spec.Matcher{Op: "equals", Scalar: "OK"}, false},
		{"number comparison", `{"equals":42}`, spec.Matcher{Op: "equals", Scalar: float64(42)}, false},
		{"bool comparison", `{"equals":true}`, spec.Matcher{Op: "equals", Scalar: true}, false},
		{"contains", `{"contains":"ready"}`, spec.Matcher{Op: "contains", Text: "ready"}, false},
		{"matches", `{"matches":"^OK$"}`, spec.Matcher{Op: "matches", Text: "^OK$"}, false},
		{"raw string", `"OK"`, spec.Matcher{}, true},
		{"raw number", `42`, spec.Matcher{}, true},
		{"raw bool", `true`, spec.Matcher{}, true},
		{"old op-value map", `{"op":"contains","value":"ready"}`, spec.Matcher{}, true},
		{"old matcher list", `[{"equals":"A"},{"contains":"B"}]`, spec.Matcher{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m spec.Matcher
			err := json.Unmarshal([]byte(tc.raw), &m)
			if tc.rejected {
				if err == nil {
					t.Fatalf("accepted noncanonical matcher %s", tc.raw)
				}
			} else if err != nil || !reflect.DeepEqual(m, tc.want) {
				t.Fatalf("got %+v (%v), want %+v", m, err, tc.want)
			}
		})
	}
}

func TestCheck_RejectsLegacyStdoutShorthand(t *testing.T) {
	for _, stdout := range []string{"PONG", "[PONG, READY]"} {
		var c spec.Step
		if err := yaml.Unmarshal([]byte("check: response\ncommand: {command: echo PONG}\nstdout: "+stdout), &c); err == nil {
			t.Fatalf("accepted noncanonical stdout matcher %s", stdout)
		}
	}
}
