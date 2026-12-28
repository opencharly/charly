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
	for _, n := range l.Order {
		errs = append(errs, n.oneStrength()...)
		errs = append(errs, n.oneAccount()...)
		stack := l.stacks[n]
		if n.kind() != "box" { // a box is on its own stack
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

// oneStrength: a node names a capability under `need:` or under `use:` (D-VAL-14). A null names none, it takes back
// what a less specific step wrote (D-DEF-5).
func (n *linkedNode) oneStrength() []error {
	need, use := field(n.Body, "need"), field(n.Body, "use")
	if need == nil || use == nil {
		return nil
	}
	var errs []error
	for word, needed := range entries(need) {
		used := field(use, word.Value)
		if used == nil {
			continue
		}
		for name, need := range entries(resolved(needed)) {
			if name.Value == "default" { // of the entries, and no name (D-DEF-4)
				continue
			}
			if use := field(used, name.Value); use != nil && use.Tag != "!!null" && need.Tag != "!!null" {
				errs = append(errs, fmt.Errorf("%s:%d: %s: names %s %s under both need: and use: (D-VAL-14)", n.File, name.Line, n.Identity, word.Value, name.Value))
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
			value = written.Value
		}
		out.WriteString(value + "\t")
	}
	return out.String()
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
		if pair := [2]*yaml.Node{other.name, e.name}; !reported[pair] {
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
	provided := map[string]providedEndpoint{}
	for _, e := range l.endpointsOf(l.stacks[n]) {
		provided[e.name.Value] = e
	}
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
		if other, ok := hosts[guest]; ok && other.port != port.Value {
			errs = append(errs, fmt.Errorf("%s:%d: %s: publishes %s at %s and %s at %s, and both are port %s of the guest (D-VAL-13)", file, name.Line, n.Identity, other.name, other.port, name.Value, port.Value, field(e.body, "port").Value))
			continue
		}
		hosts[guest] = publication{name.Value, port.Value}
	}
	return errs
}
