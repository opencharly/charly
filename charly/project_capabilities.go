package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/spec"
)

// capability is what an entry of `need:`, `use:` or `provide:` names: a type, and a name of it. A type written without
// a name (`gpu: {}`) has none, and stands for any of it (D-HW-9). To is the node the name refers to, for a type whose
// names are nodes.
type capability struct {
	Type, Name string
	To         *linkedNode
}

func (c capability) compare(other capability) int {
	return cmp.Or(cmp.Compare(c.Type, other.Type), cmp.Compare(c.Name, other.Name))
}

// capabilityEntry is what the node By, which is part of the deployment Of, writes under Under for a capability, and the
// name it writes for it. A need that comes of where By stands is not written: it is Derived.
type capabilityEntry struct {
	Of, By      *linkedNode
	Under, Name string
	Line        int
	Derived     map[string]any
}

func (e capabilityEntry) String() string {
	at := fmt.Sprintf("%s (%s:%d)", e.By.Identity, e.By.File, e.Line)
	if e.By != e.Of {
		at += " in " + e.Of.Identity
	}
	return at
}

// wantedCapability is a need or a use of a deployment, and the one entry that provides it, where a node does.
type wantedCapability struct {
	capability
	Needed  bool
	Entry   capabilityEntry
	Provide *capabilityEntry
}

// wanted are the needs and uses of a deployment: those it writes, those of its box and of all their candies, and the
// needs that the nodes inside it add (D-CAP-6, D-NEST-7). What one of them needs, the deployment needs. Those of a
// type that a node provides have the one entry the deployment sees (D-CAP-3).
func (l *projectLink) wanted(n *linkedNode) ([]wantedCapability, error) {
	table := n.Project.kinds
	needs, uses := l.capabilities("need", n), l.capabilities("use", n)
	for c, e := range n.innerNeeds() {
		if needs[c] == nil { // what the deployment writes for it says more
			needs[c] = []capabilityEntry{e}
		}
	}
	provides := l.capabilities("provide", append(n.sees(), n)...)
	all := maps.Clone(uses)
	maps.Copy(all, needs)
	var out []wantedCapability
	var errs []error
	for _, c := range slices.SortedFunc(maps.Keys(all), capability.compare) {
		if c.Type == string(ClassHost) || table.provided[c.Type] && !table.bound[c.Type] {
			continue // core, the registry or a build gives it, and no realization
		}
		if c.Name == "" && table.bound[c.Type] {
			continue // only a host has any of something
		}
		w := wantedCapability{capability: c, Needed: needs[c] != nil, Entry: all[c][0]}
		if table.provided[c.Type] {
			seen := provides[c]
			if len(seen) > 0 {
				w.Provide = &seen[0]
			}
			switch {
			case len(seen) > 1:
				errs = append(errs, fmt.Errorf("%s: %s: two nodes it sees provide the %s %s: %s, and %s (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, seen[0], seen[1]))
			case w.Needed && w.Provide == nil:
				errs = append(errs, fmt.Errorf("%s: %s: no node provides the %s %s, which %s needs; a deployment sees what its own box and candies provide, the deployments around it and those beside it (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, w.Entry))
			}
		}
		// A need has no default, so needs are held to needs and uses to uses.
		for _, same := range [][]capabilityEntry{needs[c], uses[c]} {
			other, err := w.differs(same)
			if err != nil {
				return nil, err
			}
			if other != nil {
				errs = append(errs, fmt.Errorf("%s: %s: %s and %s say different things of the %s %s, and a deployment has one need or use of it (D-CAP-3, D-CAP-6)", n.at(), n.Identity, same[0], other, c.Type, c.Name))
			}
		}
		out = append(out, w)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// differs is the first of entries that says something else than the one before all others, with every default applied. The
// default of a use does not count where a node provides the capability, because then nothing takes it.
func (w wantedCapability) differs(entries []capabilityEntry) (*capabilityEntry, error) {
	if len(entries) < 2 {
		return nil, nil
	}
	var first spec.Opaque
	for i, e := range entries {
		said, err := e.resolved(w.Type)
		if err != nil {
			return nil, err
		}
		if w.Provide != nil {
			delete(said, "default")
		}
		if i == 0 {
			first = said
		} else if !maps.EqualFunc(first, said, reflect.DeepEqual) {
			return &e, nil
		}
	}
	return nil, nil
}

// capabilities are the entries that deployments have under `need:`, `use:` or `provide:`, each with its box and all
// their candies, by what an entry names.
func (l *projectLink) capabilities(under string, deployments ...*linkedNode) map[capability][]capabilityEntry {
	out := map[capability][]capabilityEntry{}
	for _, of := range deployments {
		for _, by := range append(slices.Clone(l.stacks[of]), &stackedNode{linkedNode: of}) {
			types := field(by.Resolved, under)
			if types == nil {
				continue
			}
			for word, names := range entries(types) {
				if len(names.Content) == 0 {
					c := capability{Type: word.Value}
					out[c] = append(out[c], capabilityEntry{Of: of, By: by.linkedNode, Line: word.Line})
				}
				for name := range entries(names) {
					c := capability{Type: word.Value, Name: name.Value, To: l.targets[name]}
					if c.To != nil {
						c.Name = c.To.where()
					}
					out[c] = append(out[c], capabilityEntry{Of: of, By: by.linkedNode, Under: under, Name: name.Value, Line: name.Line})
				}
			}
		}
	}
	return out
}

// innerNeeds are what a machine needs because of the nodes written inside it: the `host` of the row of each
// one's kind (D-NEST-7). A node that the machine's own driver drives needs nothing of it.
func (n *linkedNode) innerNeeds() map[capability]capabilityEntry {
	out := map[capability]capabilityEntry{}
	kinds := n.Project.kinds.Kinds
	if kinds[n.Kind].host == nil {
		return out
	}
	for _, name := range slices.Sorted(maps.Keys(n.Placed)) {
		inner := n.Placed[name]
		if inner.IsBeside || slices.Contains(kinds[n.Kind].Drive, inner.Kind) {
			continue
		}
		for word, names := range kinds[inner.Kind].host {
			for name, derived := range names {
				out[capability{Type: word, Name: name}] = capabilityEntry{Of: n, By: inner, Line: inner.Line, Derived: derived}
			}
		}
	}
	return out
}

// sees are the other deployments whose provides one sees: those around it, those beside it, and for one that stands
// beside a node that node and the others there (DESIGN's heading "Which provide binds").
func (n *linkedNode) sees() []*linkedNode {
	var out []*linkedNode
	beside := func(of *linkedNode) {
		for _, name := range slices.Sorted(maps.Keys(of.Placed)) {
			if other := of.Placed[name]; other.IsBeside && other != n {
				out = append(out, other)
			}
		}
	}
	beside(n)
	if n.IsBeside {
		beside(n.Parent)
		return append(out, n.Parent)
	}
	for at := n; at.Parent != nil && !at.IsBeside; at = at.Parent {
		out = append(out, at.Parent)
	}
	return out
}

// capabilitiesOf gives d the needs and uses its driver grants, and a bind request for each other one that has something
// to bind: what provides it, the default of a use, or, for a type no node provides, its owner (D-CAP-4). It returns the
// uses that go without, each with the node that wrote it (D-CAP-1, D-CAP-3).
func (p *loadedProject) capabilitiesOf(n *linkedNode, d *stage.Deployment) (without []wantedCapability, err error) {
	wanted, err := p.wanted(n)
	if err != nil {
		return nil, err
	}
	table := n.Project.kinds
	need, use := map[string]any{}, map[string]any{}
	for _, w := range wanted {
		config, err := w.Entry.resolved(w.Type)
		if err != nil {
			return nil, err
		}
		if !table.bound[w.Type] {
			granted := use
			if w.Needed {
				granted = need
			}
			names, _ := granted[w.Type].(map[string]any)
			if names == nil {
				names = map[string]any{}
				granted[w.Type] = names
			}
			if w.Name != "" {
				names[w.Name] = config
			}
			continue
		}
		in := spec.BindInput{Need: spec.BindNeed{Type: spec.Word(w.Type), Name: spec.Text(w.Name), Config: config}, Deployment: p.refs[n]}
		switch {
		case w.To != nil:
			in.Need.Name = spec.Text(p.refs[w.To])
			in.Provide = &spec.BindProvide{Node: p.refs[w.To], Config: spec.Opaque{}}
		case w.Provide != nil:
			provided, err := w.Provide.resolved(w.Type)
			if err != nil {
				return nil, err
			}
			in.Provide = &spec.BindProvide{Node: p.refs[w.Provide.By], Config: provided}
		case table.provided[w.Type] && config["default"] == nil:
			without = append(without, w)
			continue
		}
		d.Bind = append(d.Bind, stage.Bind{Key: spec.Key("type:" + w.Type), Input: in})
	}
	// What the deployment needs of a type is any of it, too (D-CAP-6).
	maps.DeleteFunc(use, func(word string, names any) bool { return need[word] != nil && len(names.(map[string]any)) == 0 })
	d.Need, d.Use = need, use
	return without, nil
}

// resolved is an entry with every default applied, those of the schema too (D-DEF-3).
func (e capabilityEntry) resolved(word string) (spec.Opaque, error) {
	if e.Derived != nil {
		return e.Derived, nil
	}
	body, err := e.By.body()
	if err != nil {
		return nil, err
	}
	types, _ := body.Value[e.Under].(map[string]any)
	names, _ := types[word].(map[string]any)
	config, _ := names[e.Name].(map[string]any)
	return config, nil
}
