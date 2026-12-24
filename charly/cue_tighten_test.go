package main

// The schemas of candies, boxes and deployments are closed. Each refused case would pass an open schema, and each
// accepted one would fail a schema that is too narrow.

import (
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/encoding/yaml"
)

// validateEntity checks a YAML body against a definition of the contract's schema: closed and concrete.
func validateEntity(t *testing.T, def, body string) error {
	t.Helper()
	file, err := yaml.Extract("t.yml", body)
	if err != nil {
		t.Fatal(err)
	}
	doc := cueSchemaCtx().BuildFile(file)
	if err := doc.Err(); err != nil {
		return err
	}
	want := sharedCueSchema().LookupPath(cue.ParsePath(def))
	if err := want.Err(); err != nil {
		t.Fatal(err)
	}
	return want.Unify(doc).Validate(cue.Concrete(true))
}

func TestCueTightening_RejectsAndAccepts(t *testing.T) {
	const candyHead = "  name: x\n  description: d\n"
	const candyPlan = "  step:\n  - check: c\n    file:\n      path: /x\n"

	cases := []struct {
		name   string
		kind   string
		yaml   string
		reject bool
	}{
		// --- closed #Candy rejects unknown top-level keys ---
		{"candy unknown top-level key", "candy",
			candyHead + candyPlan + "  requir: [a]\n", true},
		// --- the service map is closed: an unknown field is a typo; a modeled field passes ---
		{"candy service unknown field rejected", "candy",
			candyHead + candyPlan + "  service:\n    s:\n      exec: /bin/x\n      autostart: true\n", true},
		{"candy service restart accepted", "candy",
			candyHead + candyPlan + "  service:\n    s:\n      exec: /bin/x\n      restart: always\n", false},
		{"candy security device typo", "candy",
			candyHead + candyPlan + "  security:\n    device: [/dev/fuse]\n", true},
		{"candy security devices correct", "candy",
			candyHead + candyPlan + "  security:\n    devices: [/dev/fuse]\n", false},
		// --- scalar-coercion parity: an unquoted int/bool env value is a string ---
		{"candy env scalar int accepted", "candy",
			candyHead + candyPlan + "  env:\n    PORT: 8080\n", false},
		{"candy env scalar bool accepted", "candy",
			candyHead + candyPlan + "  env:\n    DEBUG: true\n", false},
		{"candy env PATH forbidden", "candy",
			candyHead + candyPlan + "  env:\n    PATH: /x\n", true},
		// --- the cdp verb's operations are the closed union of its observation arms ---
		{"candy cdp valid operation accepted", "candy",
			candyHead + "  step:\n  - check: c\n    cdp:\n      session:\n        action: start\n        tab: \"1\"\n", false},
		// --- http is a builtin fact protocol verb authored as its url/endpoint union ---
		{"candy http verb accepted", "candy",
			candyHead + "  step:\n  - check: c\n    http:\n      url: http://x/\n      status: 200\n", false},

		// --- deploy: the sidecar/probes blankets are modeled; unknown key rejected ---
		{"deploy unknown key rejected", "deploy",
			"target: pod\nimage: x\nbogus_key: 1\n", true},
		{"deploy modeled fields accepted", "deploy",
			"target: pod\nimage: x\nrestart: always\npublish: {web: {port: 8080}}\n", false},
		{"deploy port field rejected", "deploy",
			"target: pod\nimage: x\nport: [\"8080:8080\"]\n", true},
		{"deploy bad restart enum rejected", "deploy",
			"target: pod\nimage: x\nrestart: sometimes\n", true},

		// --- box: closed; a port: field is forbidden ---
		{"box unknown key rejected", "box",
			"name: x\nbogus: 1\n", true},
		{"box port field rejected", "box",
			"name: x\nport: [\"8080:8080\"]\n", true},

		// --- a candy's ports are the endpoints it provides (D-CAP-8); a candy has no port list ---
		{"candy provided endpoint accepted", "candy",
			candyHead + candyPlan + "  provide: {endpoint: {web: {port: 8080, protocol: http}}}\n", false},
		{"candy endpoint udp transport accepted", "candy",
			candyHead + candyPlan + "  provide: {endpoint: {rtp: {port: 47998, transport: udp}}}\n", false},
		{"endpoint port accepted", "endpoint", "port: 8080\n", false},
		{"endpoint port out-of-range rejected", "endpoint", "port: 99999\n", true},
		{"endpoint port zero rejected", "endpoint", "port: 0\n", true},
		{"candy port list rejected", "candy",
			candyHead + candyPlan + "  port: [8080]\n", true},
		{"candy port_relay rejected", "candy",
			candyHead + candyPlan + "  port_relay: [8080]\n", true},
		// --- candy engine enum ---
		{"candy engine bogus rejected", "candy",
			candyHead + candyPlan + "  engine: bogus\n", true},
		{"candy engine podman accepted", "candy",
			candyHead + candyPlan + "  engine: podman\n", false},
		// --- secret_require key format ---
		{"candy secret key bad prefix rejected", "candy",
			candyHead + candyPlan + "  secret_require:\n  - name: X\n    description: d\n    key: aws/access-key\n", true},
		{"candy secret key valid accepted", "candy",
			candyHead + candyPlan + "  secret_require:\n  - name: X\n    description: d\n    key: charly/api-key/openrouter\n", false},
		// --- env/secret/mcp dep name+description ---
		{"candy env_require missing description rejected", "candy",
			candyHead + candyPlan + "  env_require:\n  - name: FOO\n", true},
		{"candy secret_accept invalid name rejected", "candy",
			candyHead + candyPlan + "  secret_accept:\n  - name: BAD-NAME\n    description: d\n", true},
		{"candy env_require valid accepted", "candy",
			candyHead + candyPlan + "  env_require:\n  - name: FOO\n    description: d\n", false},
		{"candy mcp_require missing description rejected", "candy",
			candyHead + candyPlan + "  mcp_require:\n  - name: srv\n", true},
		{"candy mcp_provide bad transport rejected", "candy",
			candyHead + candyPlan + "  mcp_provide:\n  - name: srv\n    url: http://x\n    transport: grpc\n", true},
		// --- var key shape ---
		{"candy var bad key rejected", "candy",
			candyHead + candyPlan + "  var:\n    bad-key: x\n", true},
		{"candy var valid key accepted", "candy",
			candyHead + candyPlan + "  var:\n    MY_VAR: x\n", false},
		// --- candy route ---
		{"candy route valid accepted", "candy",
			candyHead + candyPlan + "  route:\n    host: svc.localhost\n    port: 8080\n", false},
		{"candy route missing host rejected", "candy",
			candyHead + candyPlan + "  route:\n    port: 8080\n", true},
		{"candy route bad port rejected", "candy",
			candyHead + candyPlan + "  route:\n    host: svc.localhost\n    port: 99999\n", true},
		// --- a candy or box has no `version:` ---
		{"candy a retired version field rejected (closedness)", "candy",
			"  version: 2026.150.0000\n  name: x\n  description: d\n" + candyPlan, true},
		{"candy missing version accepted (the version stamp is removed)", "candy",
			"  name: x\n  description: d\n" + candyPlan, false},
		{"candy bad status rejected", "candy",
			candyHead + candyPlan + "  status: flaky\n", true},
		{"candy extract relative dest rejected", "candy",
			candyHead + candyPlan + "  extract:\n  - source: img:tag\n    path: /a\n    dest: rel\n", true},
		{"box a retired version field rejected (closedness)", "box",
			"name: x\nfrom: basebox\nversion: 2026.150.0000\n", true},
		// The build concurrency is the local document's section.build (D-STORE-15), never a box field.
		{"box a jobs field rejected (closedness)", "box",
			"name: x\nfrom: basebox\njobs: 4\n", true},
		// --- box check_level enum ---
		{"box bad check_level rejected", "box",
			"name: x\nfrom: basebox\ncheck_level: verbose\n", true},
		{"box valid check_level accepted", "box",
			"name: x\nfrom: basebox\ncheck_level: agent\n", false},
		// --- candy mount map (D-VOL-1): name regex / alias command / extract absolute ---
		{"candy mount bad name rejected", "candy",
			candyHead + candyPlan + "  mount:\n    Bad_Name: {path: /data}\n", true},
		{"candy mount valid accepted", "candy",
			candyHead + candyPlan + "  mount:\n    my-data: {path: /data}\n", false},
		{"candy mount empty name rejected", "candy",
			candyHead + candyPlan + "  mount:\n    \"\": {path: /data}\n", true},
		{"candy mount missing path rejected", "candy",
			candyHead + candyPlan + "  mount:\n    my-data: {}\n", true},
		{"candy alias missing command rejected", "candy",
			candyHead + candyPlan + "  alias:\n  - name: foo\n", true},
		{"candy alias missing name rejected", "candy",
			candyHead + candyPlan + "  alias:\n  - command: /bin/foo\n", true},
		{"candy alias with command accepted", "candy",
			candyHead + candyPlan + "  alias:\n  - name: foo\n    command: /bin/foo\n", false},
		{"candy extract relative path rejected", "candy",
			candyHead + candyPlan + "  extract:\n  - source: img:tag\n    path: rel/x\n    dest: /opt/x\n", true},
		{"candy extract absolute accepted", "candy",
			candyHead + candyPlan + "  extract:\n  - source: img:tag\n    path: /usr/bin/x\n    dest: /opt/x\n", false},
	}

	defs := map[string]string{"candy": "#Candy", "box": "#Box", "deploy": "#Deploy", "endpoint": "#Endpoint"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateEntity(t, defs[tc.kind], tc.yaml)
			if tc.reject && err == nil {
				t.Errorf("expected CUE to REJECT %q, but it passed", tc.name)
			}
			if !tc.reject && err != nil {
				t.Errorf("expected CUE to ACCEPT %q, but it failed: %v", tc.name, err)
			}
		})
	}
}
