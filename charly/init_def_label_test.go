package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"text/template"

	"github.com/opencharly/spec/spec"
)

// TestInitDefLabel_EmbeddedVocabNonSparse proves the embedded build vocabulary's
// supervisord init def carries non-trivial values — a sanity guard against a
// vocab edit accidentally emptying Entrypoint/ManagementTool/ManagementCommands
// (The bake(WriteLabels)→parse(ExtractMetadata) round-trip proof lives in
// sdk/deploykit/init_def_label_test.go with a literal *spec.CapabilityInitDef
// fixture.) The test calls spec.ProjectInitConfig directly (the canonical home, matching
// loader_threaded.go's production call), so this file imports neither
// sdk/loaderkit nor sdk/deploykit for it.
func TestInitDefLabel_EmbeddedVocabNonSparse(t *testing.T) {
	uf, err := embeddedDefaults()
	if err != nil {
		t.Fatalf("embeddedDefaults: %v", err)
	}
	ic := spec.ProjectInitConfig(uf, resolveInitConfigViaPlugin)
	if ic == nil || ic.Init["supervisord"] == nil {
		t.Fatal("embedded vocabulary missing supervisord init def")
	}
	def := ic.Init["supervisord"]

	if len(def.Entrypoint) == 0 || def.ManagementTool == "" || len(def.ManagementCommands) == 0 {
		t.Fatalf("embedded supervisord vocab unexpectedly sparse: %+v", def)
	}
}

// TestEmbeddedVocab_SystemdClaimsEveryUnitTypeItInstalls guards the pair that has to
// stay consistent: the unit types systemd's candy_file: CLAIMS, and the types its
// assembly_template actually COPIES and ENABLES.
//
// They were inconsistent by construction before. candy_file: listed only *.service
// while the assembly hardcoded that same extension twice, so the pair agreed only
// because both were frozen — a candy could not ship a .socket or .target at all, and
// widening one side without the other would stage units the image never copies (or
// enable a .slice, which is an error rather than a no-op).
func TestEmbeddedVocab_SystemdClaimsEveryUnitTypeItInstalls(t *testing.T) {
	uf, err := embeddedDefaults()
	if err != nil {
		t.Fatalf("embeddedDefaults: %v", err)
	}
	ic := spec.ProjectInitConfig(uf, resolveInitConfigViaPlugin)
	if ic == nil {
		t.Fatal("embedded vocabulary has no init config")
	}
	// The systemd FAMILY shares this claim/assembly pair: the machine init and the
	// container variant author their assemblies separately (extends: shares only
	// service_schema), so a widened candy_file: with a forgotten assembly edit is a
	// real hazard in either entry.
	for _, name := range []string{"systemd", "systemd-container"} {
		t.Run(name, func(t *testing.T) {
			def := ic.Init[name]
			if def == nil {
				t.Fatalf("embedded vocabulary missing %s init def", name)
			}

			claimed := map[string]bool{}
			for _, p := range def.CandyFiles {
				claimed[strings.TrimPrefix(p, "*")] = true
			}
			// The service unit is the historical floor; the rest are what the widening added.
			for _, ext := range []string{".service", ".socket", ".target"} {
				if !claimed[ext] {
					t.Errorf("%s candy_file: does not claim %s — a candy shipping one is "+
						"silently ignored, because the glob happens at the point of use", name, ext)
				}
			}

			asm := def.AssemblyTemplate
			if asm == "" {
				t.Fatalf("%s declares no assembly_template", name)
			}
			// The staged-unit DIRECTORY is read from the assembly's own mount TARGET, not
			// assumed to be /systemd: the target is an implementation detail that already
			// had to move (BuildKit does not materialize a top-level /system* target —
			// measured), and a test that pins the literal path breaks on a correct rename
			// while proving nothing about the semantics.
			m := regexp.MustCompile(`target=(/[^,\s]+)`).FindStringSubmatch(asm)
			if m == nil {
				t.Fatalf("%s assembly declares no mount target directory: %s", name, asm)
			}
			unitDir := m[1]
			// The target must NOT sit in the top-level /system* namespace: BuildKit
			// does not materialize such a mount target, so the bind mounts nothing and
			// the copy silently installs no units. This is the assertion that fails if
			// either assembly's target is reverted to /systemd — the machine init's fix
			// is a config line with no bed of its own in this repo, so this test is the
			// gate that catches its reversion.
			if strings.HasPrefix(unitDir, "/system") {
				t.Errorf("%s mounts its units at %q, inside the top-level /system* namespace "+
					"BuildKit does not materialize, so the assembly would copy no units", name, unitDir)
			}
			// The copy must not be extension-specific: a claimed type the copy misses is
			// staged into the build context and then dropped on the floor.
			if strings.Contains(asm, "cp "+unitDir+"/*.service ") {
				t.Error("the assembly still copies only *.service, so every other claimed unit " +
					"type is staged and then never installed")
			}
			// Enabling must cover the enableable claimed types...
			for _, ext := range []string{".service", ".socket", ".target"} {
				if !strings.Contains(asm, unitDir+"/*"+ext) {
					t.Errorf("the assembly never enables %s units, though candy_file: claims them", ext)
				}
			}
			// ...and must NOT enable a slice, which systemctl rejects.
			if strings.Contains(asm, "enable") && strings.Contains(asm, "*.slice") {
				t.Error("the assembly enables *.slice; a slice is a resource container referenced " +
					"by other units' Slice=, and enabling one is an error")
			}
			// An unmatched glob stays literal in sh, so a candy shipping only services would
			// otherwise fail the build on `systemctl enable '/systemd/*.socket'`.
			if !strings.Contains(asm, `[ -e "$unit" ] || continue`) {
				t.Error("the enable loop has no existence guard: an unmatched glob stays literal " +
					"in sh and would fail the build for a candy that ships only one unit type")
			}
		})
	}
}

// TestEmbeddedVocab_SystemdContainerExtends pins the ONE production use of the
// init vocabulary's `extends:` mechanism. The merge rule is zero-value
// inheritance per FIELD of ResolvedInit (spec/spec/init_extends.go): a child's
// non-empty field wins, an empty one inherits. Two consequences are asserted
// here because both are silent when wrong:
//
//   - requires_capability is non-empty in the child, so it WINS. The container
//     init must NOT inherit systemd:'s [preserve_user] — inheriting it would
//     both gate the entry on an unrelated capability and let a non-root USER
//     survive, which systemd refuses at PID 1 (exit 255 / start-limit-hit).
//   - service_schema is inherited as ONE field, service_template included. A
//     child that declares any part of service_schema wins the WHOLE field
//     instead, and the emitted init def then carries an EMPTY service_template —
//     every custom service entry fails to render against it.
func TestEmbeddedVocab_SystemdContainerExtends(t *testing.T) {
	uf, err := embeddedDefaults()
	if err != nil {
		t.Fatalf("embeddedDefaults: %v", err)
	}
	ic := spec.ProjectInitConfig(uf, resolveInitConfigViaPlugin)
	if ic == nil || ic.Init["systemd"] == nil || ic.Init["systemd-container"] == nil {
		t.Fatal("embedded vocabulary missing systemd or systemd-container init def")
	}
	base := ic.Init["systemd"]
	def := ic.Init["systemd-container"]

	if def.Extends != "" {
		t.Errorf("systemd-container still carries extends=%q; the merge did not run", def.Extends)
	}

	// The child's own non-empty slice WINS.
	for _, capability := range def.RequiresCapability {
		if capability == "preserve_user" {
			t.Errorf("systemd-container inherited requires_capability %q from systemd; a "+
				"non-empty child slice must win, or the container init is gated on the wrong "+
				"capability and the image keeps a non-root USER systemd refuses at PID 1",
				capability)
		}
	}
	if len(def.RequiresCapability) != 1 || def.RequiresCapability[0] != "init_system:systemd-container" {
		t.Errorf("systemd-container requires_capability = %v, want [init_system:systemd-container]",
			def.RequiresCapability)
	}

	// The template the child leaves empty IS inherited from the entry it names.
	if base.ServiceSchema == nil || base.ServiceSchema.ServiceTemplate == "" {
		t.Fatal("systemd declares no service_template to inherit")
	}
	if def.ServiceSchema == nil || def.ServiceSchema.ServiceTemplate == "" {
		t.Fatal("systemd-container has no service_schema.service_template; the inherited " +
			"template is missing, so every custom service entry fails to render " +
			"(service_schema is inherited as ONE field: a child must leave it empty)")
	}
	if def.ServiceSchema.ServiceTemplate != base.ServiceSchema.ServiceTemplate {
		t.Error("systemd-container's service_template is not the inherited systemd: template")
	}
}

// TestEmbeddedVocab_SystemdContainerEnablesPackagedSystemUnits exercises the
// container init's system_enable_template. It is a SECOND enable path beside
// assembly_template: the assembly enables candy-SHIPPED unit files, while this
// template enables a distro-PACKAGED unit a service: entry names with
// use_packaged. A template nobody renders is dead, and an EMPTY one emits a
// bare `RUN` that fails the build, so both are asserted here rather than left
// to a bed whose fixture may ship no packaged units.
func TestEmbeddedVocab_SystemdContainerEnablesPackagedSystemUnits(t *testing.T) {
	uf, err := embeddedDefaults()
	if err != nil {
		t.Fatalf("embeddedDefaults: %v", err)
	}
	ic := spec.ProjectInitConfig(uf, resolveInitConfigViaPlugin)
	if ic == nil || ic.Init["systemd-container"] == nil {
		t.Fatal("embedded vocabulary missing the systemd-container init def")
	}
	def := ic.Init["systemd-container"]
	if def.SystemEnableTemplate == "" {
		t.Fatal("systemd-container declares no system_enable_template — a packaged " +
			"system-scope service would never be enabled")
	}
	// Render the authored template directly: the sdk mechanism kits are for
	// PLUGINS, never the host (the import-purity gate), and this template reads
	// only .Units, so text/template produces the same text the SDK renderer does.
	tmpl, err := template.New("system-enable").Parse(def.SystemEnableTemplate)
	if err != nil {
		t.Fatalf("system_enable_template does not parse: %v", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, map[string]any{"Units": []string{"w38-packaged.service"}}); err != nil {
		t.Fatalf("rendering system_enable_template: %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, "systemctl enable w38-packaged.service") {
		t.Errorf("the rendered system-enable block does not enable the packaged unit:\n%s", got)
	}
	if strings.Contains(got, "RUN\n") {
		t.Error("the rendered system-enable block emitted a bare RUN; an empty template " +
			"would fail the build")
	}
}

// TestEmbeddedVocab_EveryServiceTemplateRendersACustomService renders a custom service
// entry that sets every field through each embedded init's own service_template, with the
// compiled-in init provider's render request — the request a deploy sends. A template
// that reads a field spec.ServiceRenderContext does not carry fails every custom service
// at deploy time, so it fails here instead. The systemd-only directives reach a unit only
// through unit_options.systemd (D-CANDY-3), so a systemd unit must carry them from there.
func TestEmbeddedVocab_EveryServiceTemplateRendersACustomService(t *testing.T) {
	uf, err := embeddedDefaults()
	if err != nil {
		t.Fatalf("embeddedDefaults: %v", err)
	}
	ic := spec.ProjectInitConfig(uf, resolveInitConfigViaPlugin)
	if ic == nil {
		t.Fatal("embedded vocabulary has no init config")
	}
	rendered := 0
	for name, def := range ic.Init {
		if def == nil || def.ServiceSchema == nil || def.ServiceSchema.ServiceTemplate == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			entry := &spec.ServiceEntry{
				Name:             "probe",
				Exec:             "/usr/local/bin/probe --serve",
				Env:              spec.StrMap{"PROBE_MODE": "serve"},
				After:            []string{"network.target"},
				Before:           []string{"probe-client"},
				Restart:          "on-failure",
				StopTimeout:      "30s",
				User:             "probe",
				WorkingDirectory: "/var/lib/probe",
				Stdout:           "journal",
				Scope:            "system",
				Enable:           true,
				UnitOptions: map[string]map[string]any{"systemd": {
					"Requires":    []any{"probe-db.service"},
					"RestartSec":  "5s",
					"WatchdogSec": "30s",
				}},
			}
			ctx := spec.BuildServiceRenderContext(entry, spec.ServiceRenderContext{Candy: "probe", SystemUnitDir: "/etc/systemd/system"})
			out, err := invokeInitResolve(spec.InitResolveRequest{Render: &spec.ServiceRenderInput{Init: def.Raw, Ctx: ctx}})
			if err != nil {
				t.Fatalf("render a custom service through init %q: %v", name, err)
			}
			var reply spec.ServiceRenderReply
			if err := json.Unmarshal(out, &reply); err != nil {
				t.Fatalf("decode the render reply: %v", err)
			}
			if reply.Rendered == nil || reply.Rendered.UnitText == "" {
				t.Fatalf("init %q rendered no unit for a custom service: %+v", name, reply.Rendered)
			}
			// An init with a unit path template places the unit; one without (supervisord)
			// hands the fragment to its own assembly.
			if def.ServiceSchema.UnitPathTemplate != "" && reply.Rendered.UnitPath == "" {
				t.Fatalf("init %q has a unit path template and rendered no path", name)
			}
			if strings.Contains(reply.Rendered.UnitText, "<no value>") {
				t.Fatalf("init %q rendered a field the render context lacks:\n%s", name, reply.Rendered.UnitText)
			}
			if strings.HasPrefix(name, "systemd") {
				for _, d := range []string{"Requires=probe-db.service", "RestartSec=5s", "WatchdogSec=30s"} {
					if !strings.Contains(reply.Rendered.UnitText, d) {
						t.Errorf("init %q: unit_options.systemd did not render %q:\n%s", name, d, reply.Rendered.UnitText)
					}
				}
			}
		})
		rendered++
	}
	if rendered == 0 {
		t.Fatal("no embedded init carries a service_template, so nothing was rendered")
	}
}
