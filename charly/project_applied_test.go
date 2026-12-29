package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/spec"
)

// TestADriverAppliesWhatItsRowLists (D-CAP-9, D-VAL-32): krun has no network, libvirt shares one with a vm, and podman one
// with a pod.
func TestADriverAppliesWhatItsRowLists(t *testing.T) {
	const need, use, give = "need: {network: {shop: {}}}", "use: {network: {shop: {}}}", "provide: {network: {shop: {}}}"
	builtins := append(schemaBuiltins(), builtinOf(schemaPlugin("vm", `#VmKind: {create: {schema.#MachineFields...}, top: ["create"], admit: [], beside: ["pod"]}`+"\n", "kind:vm")))
	node := func(kind, rest string) string { return kind + ": {description: d, from: plain, " + rest + "}" }
	for _, c := range []struct{ name, vm, root, bind, without, refused string }{
		{"its own network", "libvirt", node("vm", need+", "+give), "network shop", "", ""},
		{"that of a pod beside a pod", "krun", node("pod", need) + ", side: {" + node("pod", give) + "}", "network shop", "", ""},
		{"the use of one that drivers share", "krun", node("pod", use) + ", side: {" + node("pod", give) + "}", "network shop", "", ""},
		{"that of a pod beside a vm", "libvirt", node("vm", need) + ", side: {" + node("pod", give) + "}", "", "",
			"app: app needs the network shop of app.side, and the rows of their drivers libvirt (vm) and podman (pod) do not share a network"},
		{"the use of it", "libvirt", node("vm", use) + ", side: {" + node("pod", give) + "}", "", "network shop of app", ""},
		{"a driver without networks", "krun", node("vm", need) + ", side: {" + node("pod", give) + "}", "", "",
			"app: app needs the network shop, and the row of its driver krun lists no network under `bind`"},
		{"the use of one, beside what the driver applies", "krun", node("vm", "use: {network: {shop: {}}, env: {MODE: {default: fast}}, endpoint: {api: {}}}") + ", side: {" + node("pod", "provide: {network: {shop: {}}, endpoint: {api: {port: 80, protocol: http}}}") + "}",
			"endpoint api env MODE", "network shop of app", ""},
		{"side: a vm whose driver has none", "krun", node("vm", give) + ", side: {" + node("pod", need) + "}", "", "",
			"app.side: app.side needs the network shop of app, and the rows of their drivers podman (pod) and krun (vm) do not share a network"},
		{"a provide of it", "krun", node("vm", give), "", "", "app: app provides the network shop, and the row of its driver krun lists no network under `bind`"},
		{"the network of its cluster, whose driver drives it", "libvirt", "kubernetes: {description: d, " + give + ", in: {" + node("pod", need) + "}}", "network shop", "", ""},
		{"the variable of a pod beside a vm", "krun", node("vm", "need: {env: {DB: {}}}") + ", side: {" + node("pod", "provide: {env: {DB: {value: x}}}") + "}", "env DB", "", ""},
		{"a type of a plugin, which no driver applies", "krun", node("vm", "need: {lamp: {desk: {watt: 3}}}") + ", side: {" + node("pod", "provide: {lamp: {desk: {watt: 3}}}") + "}", "lamp desk", "", ""},
		{"another provide", "krun", node("vm", "provide: {env: {DB: {value: x}}}"), "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := loadWith(t, builtins, capabilitySource+"app: {"+c.root+"}\n", "")
			documentHost(t, "driver: {vm: "+c.vm+"}\n")
			of := spec.Ref("app")
			switch {
			case strings.HasPrefix(c.name, "side: "):
				of = "app.side"
			case strings.HasPrefix(c.root, "kubernetes: "):
				of = "app.in"
			}
			n := p.named[of]
			var d stage.Deployment
			if err := p.capabilitiesOf(n, &d); err != nil {
				t.Fatal(err)
			}
			d.Identity = of
			if err := p.applied(inTheProject(t), n, &d); err != nil {
				t.Fatal(err)
			}
			// The provider of a network that does not contain the deployment is realized before it (D-CAP-9).
			after := map[string]string{"that of a pod beside a pod": "app.side", "the use of one that drivers share": "app.side"}
			if got := fmt.Sprint(d.After); got != "["+after[c.name]+"]" {
				t.Errorf("after: %s, want %s", got, after[c.name])
			}
			bind, without := make([]string, 0, len(d.Bind)), make([]string, 0, len(d.Without))
			for _, b := range d.Bind {
				bind = append(bind, string(b.Input.Need.Type)+" "+string(b.Input.Need.Name))
			}
			for _, w := range d.Without {
				without = append(without, string(w.Type)+" "+string(w.Name)+" of "+string(w.Node))
			}
			if got := strings.Join(bind, " "); got != c.bind {
				t.Errorf("bound: %s, want %s", got, c.bind)
			}
			if got := strings.Join(without, " "); got != c.without {
				t.Errorf("without: %s, want %s", got, c.without)
			}
			if (d.Refused == nil) != (c.refused == "") || d.Refused != nil && !strings.Contains(d.Refused.Error(), c.refused) {
				t.Errorf("refused: %v, want %s", d.Refused, c.refused)
			}
		})
	}
}

// TestARecordedDriverIsTheOneAsked (D-DRV-1): the row is that of the driver that realized the deployment, not of the one
// the host selects now.
func TestARecordedDriverIsTheOneAsked(t *testing.T) {
	p, _ := loadWith(t, append(schemaBuiltins(), builtinOf(schemaPlugin("vm", `#VmKind: {create: {schema.#MachineFields...}, top: ["create"], admit: [], beside: ["pod"]}`+"\n", "kind:vm"))),
		capabilitySource+"app: {vm: {description: d, from: plain, need: {network: {shop: {}}}, provide: {network: {shop: {}}}}}\n", "")
	documentHost(t, "driver: {vm: krun}\n")
	realizedBy(t, "app", "vm", "libvirt")
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["app"], &d); err != nil {
		t.Fatal(err)
	}
	d.Identity = "app"
	if err := p.applied(inTheProject(t), p.named["app"], &d); err != nil || d.Refused != nil || len(d.Bind) != 1 {
		t.Errorf("%v, refused %v, bound %d", err, d.Refused, len(d.Bind))
	}
}

// TestTwoDriversShareANetwork (D-CAP-9): only when the rows of both have networks and list the subsystem of the other.
func TestTwoDriversShareANetwork(t *testing.T) {
	driver := func(subsystem string, bind []string, share ...string) hostDriver {
		return hostDriver{Subsystem: subsystem, driverRow: driverRow{Bind: bind, NetworkShare: share}}
	}
	has := []string{networkType}
	pod := driver("pod", has, "pod", "vm")
	for name, c := range map[string]struct {
		other hostDriver
		want  bool
	}{
		"both list the other":       {driver("vm", has, "pod"), true},
		"the other does not":        {driver("vm", has, "vm"), false},
		"the first does not":        {driver("kubernetes", has, "pod"), false},
		"the other has no networks": {driver("vm", []string{"env"}, "pod"), false},
	} {
		if got := pod.shares(c.other); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
