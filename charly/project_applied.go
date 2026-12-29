package main

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/callerror"
)

// networkType is the one capability type that two deployments share through their drivers (D-CAP-9).
const networkType = "network"

// hostDriver is the driver of a subsystem on this host, and its row (D-DRV-1).
type hostDriver struct {
	driverRow
	Subsystem, Word string
}

// shares says whether a deployment of d, whose row has networks, can be in one of the other driver (D-CAP-9).
func (d hostDriver) shares(other hostDriver) bool {
	return slices.Contains(other.Bind, networkType) &&
		slices.Contains(d.NetworkShare, other.Subsystem) && slices.Contains(other.NetworkShare, d.Subsystem)
}

// within says whether n is of or stands inside it, so that of is realized before it.
func (n *linkedNode) within(of *linkedNode) bool {
	for at := n; at != nil; at = at.Parent {
		if at == of {
			return true
		}
		if at.IsBeside {
			break
		}
	}
	return false
}

// applied holds the bindings of d to what the drivers of its deployment and of its providers can apply (D-CAP-9): a use that they cannot goes
// without, as does one of another deployment's network while core does not order the two, and d is refused for such a need, and for a network it provides that its own driver cannot make (D-VAL-32).
func (p *loadedProject) applied(ctx context.Context, n *linkedNode, d *stage.Deployment) error {
	host, err := hostProject(ctx)
	if err != nil {
		return err
	}
	if err := host.parse(); err != nil { // the rows of the drivers are those of its schema
		return err
	}
	driverOf := func(of *linkedNode) (hostDriver, error) {
		records, subsystem := p.drivenBy(of)
		word, err := recordedWord(subsystem, records)
		if err == nil && word == "" {
			word, err = host.selectedDriver(subsystem) // the row is all that is asked: no plugin of it runs
		}
		return hostDriver{host.Scopes[0].Project.kinds.drivers[word], subsystem, word}, err
	}
	own, err := driverOf(n)
	if err != nil {
		return err
	}
	var kept []stage.Bind
	for _, b := range d.Bind {
		need, provide := b.Input.Need, b.Input.Provide
		var why error
		switch {
		case !host.Scopes[0].Project.kinds.applied[string(need.Type)]:
		case !slices.Contains(own.Bind, string(need.Type)):
			why = callerror.Errorf("unmet", "%s: %s needs the %s %s, and the row of its driver %s lists no %s under `bind` (D-VAL-32)", d.Identity, b.Node, need.Type, need.Name, own.Word, need.Type)
		case need.Type == networkType:
			other, err := driverOf(p.named[provide.Node])
			if err != nil {
				return err
			}
			switch {
			case !own.shares(other):
				why = callerror.Errorf("unmet", "%s: %s needs the network %s of %s, and the rows of their drivers %s (%s) and %s (%s) do not share a network (D-VAL-32)", d.Identity, b.Node, need.Name, provide.Node, own.Word, own.Subsystem, other.Word, other.Subsystem)
			case !n.within(p.named[provide.Node]):
				// The provider is realized before its users and removed after them (D-CAP-9), and core changes one
				// deployment per request: only nesting orders two.
				why = callerror.Errorf("unmet", "%s: %s needs the network %s of %s, and core does not yet realize the provider of a network before its users (D-CAP-9, opencharly/charly#1942)", d.Identity, b.Node, need.Name, provide.Node)
			}
		}
		switch {
		case why == nil:
			kept = append(kept, b)
		case b.Needed:
			d.Refused = errors.Join(d.Refused, why)
		default:
			d.Without = append(d.Without, stage.Without{Type: need.Type, Name: need.Name, Node: b.Node})
		}
	}
	d.Bind = kept
	if slices.Contains(own.Bind, networkType) {
		return nil
	}
	provides := p.capabilities("provide", n)
	for _, c := range slices.SortedFunc(maps.Keys(provides), capability.compare) {
		if c.Type == networkType {
			d.Refused = errors.Join(d.Refused, callerror.Errorf("unmet", "%s: %s provides the network %s, and the row of its driver %s lists no network under `bind` (D-VAL-32)", d.Identity, p.refs[provides[c][0].By], c.Name, own.Word))
		}
	}
	return nil
}
