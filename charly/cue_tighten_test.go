package main

// Proves the SCHEMA TIGHTENING has teeth: the closed candy/box structs, live-verb
// method enums, and scalar-coercion parity behave as intended. Each REJECT case
// would PASS under the old loose schema (open `...` / blanket `{...}`) — so this
// file is the regression guard against re-loosening. Each ACCEPT case guards
// against over-tightening. The vm-body schema cases are covered by the VM plugin's
// port tests (the VM schema belongs to the external plugin, not core).

import (
	"strings"
	"testing"
)

// validateKindBody validates a YAML body AS an entity of `kind` (the body is the
// entity's own fields). Validates CONCRETELY (not just closed), matching the real
// load-time gate for the #<Kind>Value-gated kinds (validateKindValueCUE).
func validateKindBody(t *testing.T, kind, yamlBody string) error {
	t.Helper()
	doc, err := requireProjectLoader().CueDocFromYAML("t.yml", []byte(yamlBody))
	if err != nil {
		return err
	}
	return requireProjectLoader().ValidateEntityCUEWithGates(kind, "t.yml:"+kind, doc, loaderThreaded().KindGates)
}

func TestCueTightening_RejectsAndAccepts(t *testing.T) {
	// candy cases go through the node-form manifest validator: the body is
	// wrapped as a compact node-form entity `x: {candy: <body>}` (the FULL body
	// inline in the kind value; plan steps author the plugin-verb sugar the
	// parse-time desugar rewrites — the authored plugin:/plugin_input: envelope
	// is a hard load error).
	candy := func(body string) string {
		var b strings.Builder
		b.WriteString("x:\n")
		for _, ln := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
			if strings.TrimSpace(ln) == "" {
				continue
			}
			b.WriteString(ln + "\n")
		}
		return b.String()
	}
	const candyHead = "  name: x\n  description: d\n"
	const candyPlan = "  step:\n  - check: c\n    file:\n      path: /x\n"

	cases := []struct {
		name   string
		kind   string // "candy" → manifest validator; else entity-body validator
		yaml   string
		reject bool
	}{
		// --- closed #Candy rejects unknown top-level keys (replaces the Go typo guard) ---
		{"candy unknown top-level key", "candy",
			candy(candyHead + candyPlan + "  requir: [a]\n"), true},
		// --- the service map is closed: an unknown field is a typo; a modeled field passes ---
		{"candy service unknown field rejected", "candy",
			candy(candyHead + candyPlan + "  service:\n    s:\n      exec: /bin/x\n      autostart: true\n"), true},
		{"candy service restart accepted", "candy",
			candy(candyHead + candyPlan + "  service:\n    s:\n      exec: /bin/x\n      restart: always\n"), false},
		{"candy security device typo", "candy",
			candy(candyHead + candyPlan + "  security:\n    device: [/dev/fuse]\n"), true},
		{"candy security devices correct", "candy",
			candy(candyHead + candyPlan + "  security:\n    devices: [/dev/fuse]\n"), false},
		// --- scalar-coercion parity: an unquoted int/bool env value is a string ---
		{"candy env scalar int accepted", "candy",
			candy(candyHead + candyPlan + "  env:\n    PORT: 8080\n"), false},
		{"candy env scalar bool accepted", "candy",
			candy(candyHead + candyPlan + "  env:\n    DEBUG: true\n"), false},
		{"candy env PATH forbidden", "candy",
			candy(candyHead + candyPlan + "  env:\n    PATH: /x\n"), true},
		// --- the cdp verb's operations are the closed union of its observation arms ---
		{"candy cdp valid operation accepted", "candy",
			candy(candyHead + "  step:\n  - check: c\n    cdp:\n      session:\n        action: start\n        tab: \"1\"\n"), false},
		// --- http is a builtin fact protocol verb authored as its url/endpoint union ---
		{"candy http verb accepted", "candy",
			candy(candyHead + "  step:\n  - check: c\n    http:\n      url: http://x/\n      status: 200\n"), false},

		// --- vm: the libvirt blanket {...} is now a CLOSED model ---
		// --- vm source discriminated union: cross-arm field forbidden ---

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

		// --- vm ssh: closed; its host port is the deployment's `ssh` publication (D-PUB-1) ---

		// --- a candy's ports are the endpoints it provides (D-CAP-8); a candy has no port list ---
		{"candy provided endpoint accepted", "candy",
			candy(candyHead + candyPlan + "  provide: {endpoint: {web: {port: 8080, protocol: http}}}\n"), false},
		{"candy endpoint udp transport accepted", "candy",
			candy(candyHead + candyPlan + "  provide: {endpoint: {rtp: {port: 47998, transport: udp}}}\n"), false},
		{"candy endpoint port out-of-range rejected", "candy",
			candy(candyHead + candyPlan + "  provide: {endpoint: {web: {port: 99999}}}\n"), true},
		{"candy endpoint port zero rejected", "candy",
			candy(candyHead + candyPlan + "  provide: {endpoint: {web: {port: 0}}}\n"), true},
		{"candy port list rejected", "candy",
			candy(candyHead + candyPlan + "  port: [8080]\n"), true},
		{"candy port_relay rejected", "candy",
			candy(candyHead + candyPlan + "  port_relay: [8080]\n"), true},
		// --- cutover #9: candy engine enum (replaces validateEngineConfig candy enum) ---
		{"candy engine bogus rejected", "candy",
			candy(candyHead + candyPlan + "  engine: bogus\n"), true},
		{"candy engine podman accepted", "candy",
			candy(candyHead + candyPlan + "  engine: podman\n"), false},
		// --- cutover #9: secret_require key format (replaces validateSecretDeps key check) ---
		{"candy secret key bad prefix rejected", "candy",
			candy(candyHead + candyPlan + "  secret_require:\n  - name: X\n    description: d\n    key: aws/access-key\n"), true},
		{"candy secret key valid accepted", "candy",
			candy(candyHead + candyPlan + "  secret_require:\n  - name: X\n    description: d\n    key: charly/api-key/openrouter\n"), false},
		// --- cutover #9: env/secret/mcp dep name+description (replaces validateDepEntries/validateMCPDeps) ---
		{"candy env_require missing description rejected", "candy",
			candy(candyHead + candyPlan + "  env_require:\n  - name: FOO\n"), true},
		{"candy secret_accept invalid name rejected", "candy",
			candy(candyHead + candyPlan + "  secret_accept:\n  - name: BAD-NAME\n    description: d\n"), true},
		{"candy env_require valid accepted", "candy",
			candy(candyHead + candyPlan + "  env_require:\n  - name: FOO\n    description: d\n"), false},
		{"candy mcp_require missing description rejected", "candy",
			candy(candyHead + candyPlan + "  mcp_require:\n  - name: srv\n"), true},
		{"candy mcp_provide bad transport rejected", "candy",
			candy(candyHead + candyPlan + "  mcp_provide:\n  - name: srv\n    url: http://x\n    transport: grpc\n"), true},
		// --- cutover #9: var key shape + run-step mode (replaces validateCandyTasks var-key/mode) ---
		{"candy var bad key rejected", "candy",
			candy(candyHead + candyPlan + "  var:\n    bad-key: x\n"), true},
		{"candy var valid key accepted", "candy",
			candy(candyHead + candyPlan + "  var:\n    MY_VAR: x\n"), false},
		{"candy run step bad mode rejected", "candy",
			candy(candyHead + "  step:\n  - run: mk\n    mkdir: /a\n    mode: \"9999\"\n"), true},
		// --- cutover #9: Op-level checks (replaces validateOps/validateCheck declarative checks) ---
		{"candy check bad timeout rejected", "candy",
			candy(candyHead + "  step:\n  - check: c\n    http:\n      url: http://x/\n      status: 200\n    timeout: notaduration\n"), true},
		{"candy check bad context rejected", "candy",
			candy(candyHead + "  step:\n  - check: c\n    file: /x\n    context: [weird]\n"), true},
		{"candy check bad matcher op rejected", "candy",
			candy(candyHead + "  step:\n  - check: c\n    command: x\n    context: [runtime]\n    stdout:\n    - mystery: \"?\"\n"), true},
		// There are no mcp/spice/libvirt bogus-method or port out-of-range REJECT
		// cases here: the per-verb method enums and verb-exclusive field constraints
		// are not on core #Op — each
		// lives in its plugin's served input def (#McpInput/#SpiceInput/#LibvirtInput/
		// #PortInput), validated at dispatch (validateAuthoredPluginInput), not by
		// the core manifest gate this test exercises.
		// --- cutover #9: candy route (replaces deleted validateRoutes) ---
		{"candy route valid accepted", "candy",
			candy(candyHead + candyPlan + "  route:\n    host: svc.localhost\n    port: 8080\n"), false},
		{"candy route missing host rejected", "candy",
			candy(candyHead + candyPlan + "  route:\n    port: 8080\n"), true},
		{"candy route bad port rejected", "candy",
			candy(candyHead + candyPlan + "  route:\n    host: svc.localhost\n    port: 99999\n"), true},
		// --- the schema-versioning-removal cutover deleted the CalVer rule: a
		// candy/box `version:` is now an UNKNOWN (closed) field, rejected by
		// closedness — not a format rule. The bare "missing version" case is
		// deleted (a version-less candy/box is valid). ---
		{"candy a retired version field rejected (closedness)", "candy",
			candy("  version: 2026.150.0000\n  name: x\n  description: d\n" + candyPlan), true},
		{"candy missing version accepted (the version stamp is removed)", "candy",
			candy("  name: x\n  description: d\n" + candyPlan), false},
		{"candy bad status rejected", "candy",
			candy(candyHead + candyPlan + "  status: flaky\n"), true},
		{"candy extract relative dest rejected", "candy",
			candy(candyHead + candyPlan + "  extract:\n  - source: img:tag\n    path: /a\n    dest: rel\n"), true},
		{"box a retired version field rejected (closedness)", "box",
			"name: x\nfrom: basebox\nversion: 2026.150.0000\n", true},
		// The build concurrency is the local document's section.build (D-STORE-15), never a box field.
		{"box a jobs field rejected (closedness)", "box",
			"name: x\nfrom: basebox\njobs: 4\n", true},
		// --- cutover #9: box check_level enum (replaces validateBuildAndDistro check_level) ---
		{"box bad check_level rejected", "box",
			"name: x\nfrom: basebox\ncheck_level: verbose\n", true},
		{"box valid check_level accepted", "box",
			"name: x\nfrom: basebox\ncheck_level: agent\n", false},
		// --- cutover #9: distro repo name required (replaces validatePkgConfig repo-name) ---
		// --- cutover #9: candy mount map (D-VOL-1): name regex / alias command / extract absolute ---
		{"candy mount bad name rejected", "candy",
			candy(candyHead + candyPlan + "  mount:\n    Bad_Name: {path: /data}\n"), true},
		{"candy mount valid accepted", "candy",
			candy(candyHead + candyPlan + "  mount:\n    my-data: {path: /data}\n"), false},
		{"candy mount empty name rejected", "candy",
			candy(candyHead + candyPlan + "  mount:\n    \"\": {path: /data}\n"), true},
		{"candy mount missing path rejected", "candy",
			candy(candyHead + candyPlan + "  mount:\n    my-data: {}\n"), true},
		{"candy alias missing command rejected", "candy",
			candy(candyHead + candyPlan + "  alias:\n  - name: foo\n"), true},
		{"candy alias missing name rejected", "candy",
			candy(candyHead + candyPlan + "  alias:\n  - command: /bin/foo\n"), true},
		{"candy alias with command accepted", "candy",
			candy(candyHead + candyPlan + "  alias:\n  - name: foo\n    command: /bin/foo\n"), false},
		{"candy extract relative path rejected", "candy",
			candy(candyHead + candyPlan + "  extract:\n  - source: img:tag\n    path: rel/x\n    dest: /opt/x\n"), true},
		{"candy extract absolute accepted", "candy",
			candy(candyHead + candyPlan + "  extract:\n  - source: img:tag\n    path: /usr/bin/x\n    dest: /opt/x\n"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.kind == "candy" {
				err = requireProjectLoader().ValidateCandyManifestCUE("t.yml", []byte(tc.yaml), loaderThreaded(), requireLoaderParser())
			} else {
				err = validateKindBody(t, tc.kind, tc.yaml)
			}
			if tc.reject && err == nil {
				t.Errorf("expected CUE to REJECT %q, but it passed", tc.name)
			}
			if !tc.reject && err != nil {
				t.Errorf("expected CUE to ACCEPT %q, but it failed: %v", tc.name, err)
			}
		})
	}
}
