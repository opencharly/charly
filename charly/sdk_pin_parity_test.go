package main

// sdk_pin_parity_test.go — the control that keeps the compiled plugin set on ONE sdk line.
//
// Every plugin charly compiles in is a Go module with its own `require github.com/opencharly/sdk`,
// and Go's minimal version selection builds the whole binary against the HIGHEST of them. So a
// single plugin lifted onto a newer sdk silently raises the sdk the binary is built against, and a
// plugin still on an older API line then stops compiling — the failure charly#1569 measured as
// `sdk.NewMeta` argument-type errors in plugin-vm while charly's own tree looked untouched.
//
// The invariant that prevents it: whatever `go list -m` resolves for sdk is the version charly's
// own go.mod declares. If a plugin requires something newer, the two disagree and this test names
// the plugins that outran the pin.

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestPluginSDKPinsDoNotOutrunCharlysRequire(t *testing.T) {
	declared := requiredVersion(t, "github.com/opencharly/sdk")
	resolved := moduleVersion(t, "github.com/opencharly/sdk")
	if resolved == declared {
		return
	}
	var offenders []string
	for _, edge := range strings.Split(goOutput(t, "go", "mod", "graph"), "\n") {
		fields := strings.Fields(edge)
		if len(fields) != 2 || fields[1] != "github.com/opencharly/sdk@"+resolved {
			continue
		}
		offenders = append(offenders, fields[0]+" requires "+fields[1])
	}
	t.Fatalf("the build resolves sdk %s but charly requires %s — a module requires a newer sdk than "+
		"charly's pin, which rebuilds the whole plugin set against a different API line (charly#1569):\n  %s",
		resolved, declared, strings.Join(offenders, "\n  "))
}

// requiredVersion returns the version charly's go.mod declares for module.
func requiredVersion(t *testing.T, module string) string {
	t.Helper()
	b, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == module {
			return f[1]
		}
	}
	t.Fatalf("charly's go.mod does not require %s", module)
	return ""
}

// moduleVersion returns the version minimal version selection resolves for module.
func moduleVersion(t *testing.T, module string) string {
	t.Helper()
	return strings.TrimSpace(goOutput(t, "go", "list", "-m", "-f", "{{.Version}}", module))
}

func goOutput(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		t.Fatalf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return string(out)
}
