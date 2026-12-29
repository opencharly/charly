package main

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// rules judges what core states over a node and its stack, and no schema and no kind can (DESIGN's
// heading "Validation"): D-VAL-13, D-VAL-14, D-VAL-15 and D-VAL-33, and D-CAP-3.
func (l *projectLink) rules() []error {
	var errs []error
	reported := map[[2]*yaml.Node]bool{}
	errs = append(errs, l.oneStrength(l.local.file, "default", l.local.body)...)
	judged := map[*project]bool{}
	for _, n := range l.Order {
		if !judged[n.Project] {
			judged[n.Project] = true
			for _, doc := range n.Project.Docs {
				errs = append(errs, l.oneStrength(doc.File, "default", doc.Directives["default"])...)
			}
		}
		errs = append(errs, l.oneStrength(n.File, n.Identity, n.Body)...)
		errs = append(errs, l.oneStrength(n.File, n.Identity+": default", field(n.Body, "default"))...)
		errs = append(errs, n.oneAccount()...)
		stack := l.stacks[n]
		switch {
		case n.deployment():
			stack = []*stackedNode{{linkedNode: n}} // its body holds what its box and candies provide (D-DEF-7)
		case n.kind() != "box": // a box is on its own stack
			stack = append(slices.Clone(stack), &stackedNode{linkedNode: n})
		}
		errs = append(errs, l.distinctAddresses(n, stack, reported)...)
		errs = append(errs, l.published(n)...)
		if n.deployment() {
			if _, err := l.wanted(n); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

// oneStrength: a node, and each `default:`, names a capability under `need:` or under `use:` (D-VAL-14). A null names none, it takes back
// what a less specific step wrote (D-DEF-5).
func (l *projectLink) oneStrength(file, who string, body *yaml.Node) []error {
	type named struct{ under, name string }
	var errs []error
	seen := map[capability]named{}
	for _, under := range []string{"need", "use"} {
		types := field(body, under)
		if types == nil {
			continue
		}
		for word, names := range entries(types) {
			if withoutName(names) { // any entry of the type is a capability too
				c := capability{Type: word.Value}
				if _, again := seen[c]; again {
					errs = append(errs, fmt.Errorf("%s:%d: %s: names %s under both need: and use: (D-VAL-14)", file, word.Line, who, word.Value))
				}
				seen[c] = named{under: under}
			}
			for name, value := range entries(names) {
				if name.Value == "default" || value.Tag == "!!null" { // the default of the entries is no name (D-DEF-4)
					continue
				}
				c := capability{Type: word.Value, Name: name.Value, To: l.targets[name]}
				if c.To != nil {
					c.Name = "" // two names can name one node
				}
				first, again := seen[c]
				switch {
				case !again:
					seen[c] = named{under, name.Value}
				case first.name == name.Value && first.under == under:
					errs = append(errs, fmt.Errorf("%s:%d: %s: names %s %s twice under %s: (D-VAL-14)", file, name.Line, who, word.Value, name.Value, under))
				case first.name == name.Value:
					errs = append(errs, fmt.Errorf("%s:%d: %s: names %s %s under both need: and use: (D-VAL-14)", file, name.Line, who, word.Value, name.Value))
				default:
					errs = append(errs, fmt.Errorf("%s:%d: %s: names one %s twice, as %s under %s: and as %s under %s: (D-VAL-14)", file, name.Line, who, word.Value, first.name, first.under, name.Value, under))
				}
			}
		}
	}
	return errs
}

// oneAccount: a step and a file say once whose they are, by `scope` or by the name of an account (D-VAL-33).
func (n *linkedNode) oneAccount() []error {
	var errs []error
	twice := func(at *yaml.Node, what, account string) {
		if field(at, "scope") != nil && field(at, account) != nil {
			errs = append(errs, fmt.Errorf("%s:%d: %s: %s: writes both scope and %s; it says its account once (D-VAL-33)", n.File, at.Line, n.Identity, what, account))
		}
	}
	w := schemaWalk{table: n.Project.kinds, step: func(step *yaml.Node) {
		name := "step"
		if run := field(step, "run"); run != nil {
			name = "run: " + run.Value
		}
		twice(step, name, "run_as")
	}, file: func(path, file *yaml.Node) {
		twice(file, "file "+path.Value, "owner")
	}}
	w.mapping(n.Body, n.forms)
	return errs
}

// providedEndpoint is an endpoint a candy provides.
type providedEndpoint struct {
	file string
	name *yaml.Node
	body *yaml.Node
}

func (e providedEndpoint) at() string { return fmt.Sprintf("%s:%d", e.file, e.name.Line) }

// address is the written value of each of fields, and a tab after each.
func (e providedEndpoint) address(fields ...string) string {
	var out strings.Builder
	for _, name := range fields {
		value := ""
		if name == "transport" {
			value = "tcp" // the default of #Endpoint
		}
		if written := field(e.body, name); written != nil {
			value = plainText(written)
		}
		out.WriteString(value + "\t")
	}
	return out.String()
}

// plainText is the value of a scalar, and the same for each way to write one number.
func plainText(n *yaml.Node) string {
	if value, err := plain(n); err == nil {
		return fmt.Sprint(value)
	}
	return n.Value
}

// endpointsOf are the endpoints that a stack provides, those included that a node takes from its source.
func (l *projectLink) endpointsOf(stack []*stackedNode) []providedEndpoint {
	var out []providedEndpoint
	for _, candy := range stack {
		if endpoints := field(field(candy.Resolved, "provide"), "endpoint"); endpoints != nil {
			for name, body := range entries(endpoints) {
				if body = resolved(body); field(body, "port") != nil {
					_, file := l.writerOf(candy.linkedNode, name)
					out = append(out, providedEndpoint{file, name, body})
				}
			}
		}
	}
	return out
}

// providedBy are the endpoints the stack of a node provides, by name.
func (l *projectLink) providedBy(n *linkedNode) map[string]providedEndpoint {
	provided := map[string]providedEndpoint{}
	for _, e := range l.endpointsOf([]*stackedNode{{linkedNode: n}}) {
		provided[e.name.Value] = e
	}
	return provided
}

// distinctAddresses: two endpoints of one stack never share a whole address (D-VAL-15). A pair is reported at the
// first stack that holds both.
func (l *projectLink) distinctAddresses(n *linkedNode, stack []*stackedNode, reported map[[2]*yaml.Node]bool) []error {
	var errs []error
	first := map[string]providedEndpoint{}
	for _, e := range l.endpointsOf(stack) {
		address := e.address("port", "transport", "protocol", "host", "path")
		other, taken := first[address]
		if !taken {
			first[address] = e
			continue
		}
		if pair := [2]*yaml.Node{other.name, e.name}; !reported[pair] && !reported[[2]*yaml.Node{e.name, other.name}] {
			reported[pair] = true
			errs = append(errs, fmt.Errorf("%s: %s: endpoints %s (%s) and %s have the same address (D-VAL-15)", e.at(), n.Identity, other.name.Value, other.at(), e.name.Value))
		}
	}
	return errs
}

// published: a deployment publishes endpoints its stack provides, and one guest port to one host port (D-VAL-13).
func (l *projectLink) published(n *linkedNode) []error {
	publish := field(n.Resolved, "publish")
	if publish == nil || !n.deployment() {
		return nil
	}
	provided := l.providedBy(n)
	var errs []error
	type publication struct{ name, port string }
	hosts := map[string]publication{}
	for name, body := range entries(publish) {
		_, file := l.writerOf(n, name)
		e, ok := provided[name.Value]
		if !ok {
			errs = append(errs, fmt.Errorf("%s:%d: %s: publishes %q, and its stack provides no such endpoint%s (D-VAL-13)", file, name.Line, n.Identity, name.Value, nearest(name.Value, names(provided))))
			continue
		}
		port := field(resolved(body), "port")
		if port == nil || port.Tag != "!!int" { // `auto`, or none written: it names no host port
			continue
		}
		guest := e.address("port", "transport")
		if other, ok := hosts[guest]; ok && other.port != plainText(port) {
			errs = append(errs, fmt.Errorf("%s:%d: %s: publishes %s at %s and %s at %s, and both are port %s of the guest (D-VAL-13)", file, name.Line, n.Identity, other.name, other.port, name.Value, port.Value, field(e.body, "port").Value))
			continue
		}
		hosts[guest] = publication{name.Value, plainText(port)}
	}
	return errs
}
