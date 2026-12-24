package main

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"
	"text/template"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// initVocabulary reads the init systems of charly.yml, each with what it extends.
func initVocabulary(t *testing.T) map[string]*spec.ResolvedInit {
	t.Helper()
	b, err := os.ReadFile("charly.yml")
	if err != nil {
		t.Fatal(err)
	}
	var nodes map[string]yaml.Node
	if err := yaml.Unmarshal(b, &nodes); err != nil {
		t.Fatal(err)
	}
	inits := map[string]*spec.ResolvedInit{}
	for name, node := range nodes {
		var entry struct {
			Init *spec.ResolvedInit `yaml:"init"`
		}
		if node.Kind != yaml.MappingNode {
			continue
		}
		if err := node.Decode(&entry); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if entry.Init != nil {
			inits[name] = entry.Init
		}
	}
	spec.ApplyInitExtends(inits)
	return inits
}

// TestInitDefLabel_VocabNonSparse: supervisord has its entrypoint, its tool and its commands.
func TestInitDefLabel_VocabNonSparse(t *testing.T) {
	inits := initVocabulary(t)
	if inits["supervisord"] == nil {
		t.Fatal("charly.yml missing supervisord init def")
	}
	def := inits["supervisord"]

	if len(def.Entrypoint) == 0 || def.ManagementTool == "" || len(def.ManagementCommands) == 0 {
		t.Fatalf("supervisord unexpectedly sparse: %+v", def)
	}
}

// TestVocab_SystemdClaimsEveryUnitTypeItInstalls: the unit types that candy_file claims are the ones that the
// assembly copies and enables, for the systemd of a machine and of a container.
func TestVocab_SystemdClaimsEveryUnitTypeItInstalls(t *testing.T) {
	inits := initVocabulary(t)
	for _, name := range []string{"systemd", "systemd-container"} {
		t.Run(name, func(t *testing.T) {
			def := inits[name]
			if def == nil {
				t.Fatalf("charly.yml missing %s init def", name)
			}

			claimed := map[string]bool{}
			for _, p := range def.CandyFiles {
				claimed[strings.TrimPrefix(p, "*")] = true
			}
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
			// The directory of the units is the target of the mount in the assembly.
			m := regexp.MustCompile(`target=(/[^,\s]+)`).FindStringSubmatch(asm)
			if m == nil {
				t.Fatalf("%s assembly declares no mount target directory: %s", name, asm)
			}
			unitDir := m[1]
			// BuildKit does not create a mount target that begins with /system, so the copy would find no units.
			if strings.HasPrefix(unitDir, "/system") {
				t.Errorf("%s mounts its units at %q, inside the top-level /system* namespace "+
					"BuildKit does not materialize, so the assembly would copy no units", name, unitDir)
			}
			// The copy must not be extension-specific: a claimed type the copy misses is
			// staged into the build context and then dropped on the floor.
			if strings.Contains(asm, "cp "+unitDir+"/*.service ") {
				t.Error("the assembly copies only *.service, so every other claimed unit " +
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

// TestVocab_SystemdContainerEnablesPackagedSystemUnits: system_enable_template enables a unit that a package of the
// distro brings. An empty one would give a bare `RUN`, which fails the build.
func TestVocab_SystemdContainerEnablesPackagedSystemUnits(t *testing.T) {
	inits := initVocabulary(t)
	if inits["systemd-container"] == nil {
		t.Fatal("charly.yml missing the systemd-container init def")
	}
	def := inits["systemd-container"]
	if def.SystemEnableTemplate == "" {
		t.Fatal("systemd-container declares no system_enable_template — a packaged " +
			"system-scope service would never be enabled")
	}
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

// TestVocab_SystemdContainerExtends: systemd-container takes the service schema of systemd, as one field, and keeps
// its own requires_capability. With preserve_user of systemd, an image would keep a non-root user, which systemd
// refuses as process 1.
func TestVocab_SystemdContainerExtends(t *testing.T) {
	inits := initVocabulary(t)
	if inits["systemd"] == nil || inits["systemd-container"] == nil {
		t.Fatal("charly.yml missing systemd or systemd-container init def")
	}
	base := inits["systemd"]
	def := inits["systemd-container"]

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
