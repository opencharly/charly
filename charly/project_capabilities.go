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
	"go.yaml.in/yaml/v4"
)

// capability is what an entry of `need:`, `use:` or `provide:` names: a type, and a name of it. A type written without
// a name (`gpu: {}`) has none, and its type says what that means: any GPU (D-HW-9). To is the node the name refers to, for a type whose
// names are nodes.
type capability struct {
	Type, Name string
	To         *linkedNode
}

func (c capability) compare(other capability) int {
	return cmp.Or(cmp.Compare(c.Type, other.Type), cmp.Compare(c.Name, other.Name))
}

// capabilityEntry is what the node By, which is part of the deployment Of, has under Under for a capability, and the
// name it has for it. Writer writes it, at File and Line: By itself, or what By takes it from, or nil for the local document. A need that comes of where
// By stands is not written: it is Derived.
type capabilityEntry struct {
	Of, By      *linkedNode
	Writer      *linkedNode
	Under, Name string
	File        string
	Line        int
	Derived     map[string]any
}

func (e capabilityEntry) String() string {
	at := fmt.Sprintf("%s (%s:%d)", e.By.Identity, e.File, e.Line)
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
// type that a node provides have the one entry the deployment sees, and in its own stack one node provides a capability,
// asked for or not, for a provide is fixed (D-CAP-3). What an inner node adds holds as the
// deployment writes it, where it does.
func (l *projectLink) wanted(n *linkedNode) ([]wantedCapability, error) {
	needs, uses, derived := l.capabilities("need", n), l.capabilities("use", n), n.innerNeeds()
	provides := l.capabilities("provide", append(n.sees(), n)...)
	all := maps.Clone(derived)
	for c, written := range uses {
		all[c] = written
	}
	for c, written := range needs {
		all[c] = append(written, uses[c]...)
	}
	var out []wantedCapability
	var errs []error
	own := l.capabilities("provide", n)
	for _, c := range slices.SortedFunc(maps.Keys(own), capability.compare) {
		if by := own[c]; len(by) > 1 && c.Name != "" && l.tableOf(by[0].Writer).bound[c.Type] {
			errs = append(errs, fmt.Errorf("%s: %s: two nodes of its stack provide the %s %s: %s, and %s (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, by[0], by[1]))
		}
	}
	for _, c := range slices.SortedFunc(maps.Keys(all), capability.compare) {
		// The registry or a build gives these, and the load has refused one that nothing gives.
		all[c] = slices.DeleteFunc(all[c], func(e capabilityEntry) bool {
			table := l.tableOf(e.Writer)
			return table.provided[c.Type] && !table.bound[c.Type]
		})
		if len(all[c]) == 0 {
			continue
		}
		table := l.tableOf(all[c][0].Writer)
		if i := slices.IndexFunc(all[c], func(e capabilityEntry) bool { return l.tableOf(e.Writer).bound[c.Type] != table.bound[c.Type] }); i > 0 {
			errs = append(errs, fmt.Errorf("%s: %s: %s and %s write the type %s of two versions of its plugin, and a node provides it in one of them only (D-REF-6)", n.at(), n.Identity, all[c][0], all[c][i], c.Type))
			continue
		}
		if c.Name == "" && table.bound[c.Type] {
			continue // the names of such a type are a map, and an empty one asks for none; only a host has any of something
		}
		if len(table.typeRefs[c.Type]) > 0 && c.To == nil {
			errs = append(errs, fmt.Errorf("%s: %s: %s names the %s %q, and the `default:` of the local document can name no node of a project (D-REF-2)", n.at(), n.Identity, all[c][0], c.Type, c.Name))
			continue
		}
		w := wantedCapability{capability: c, Needed: needs[c] != nil || derived[c] != nil, Entry: all[c][0]}
		if table.provided[c.Type] {
			seen := provides[c]
			if len(seen) > 0 {
				w.Provide = &seen[0]
			}
			switch {
			case len(own[c]) > 1: // said above
			case len(seen) > 1:
				errs = append(errs, fmt.Errorf("%s: %s: two nodes it sees provide the %s %s: %s, and %s (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, seen[0], seen[1]))
			case w.Needed && w.Provide == nil:
				errs = append(errs, fmt.Errorf("%s: %s: no node provides the %s %s, which %s needs; a deployment sees what its own box and candies provide, the deployments around it and those beside it (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, w.Entry))
			}
		}
		one, other, err := w.differ(all[c])
		if err != nil {
			return nil, err
		}
		if other != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %s and %s say different things of the %s %s, and a deployment has one need or use of it (D-CAP-3, D-CAP-6)", n.at(), n.Identity, one, other, c.Type, c.Name))
		}
		out = append(out, w)
	}
	errs = append(errs, n.anyBesideOne(out)...)
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// anyBesideOne are the errors of a use of any of a type beside a use of one by its name: any of them satisfies the first
// (D-HW-9), and a driver that is asked for the one alone would leave it with nothing. A need of the type satisfies both.
func (n *linkedNode) anyBesideOne(wanted []wantedCapability) []error {
	var errs []error
	for _, w := range wanted {
		if w.Name != "" || w.Needed {
			continue
		}
		named := slices.DeleteFunc(slices.Clone(wanted), func(other wantedCapability) bool { return other.Type != w.Type || other.Name == "" })
		if len(named) > 0 && !slices.ContainsFunc(named, func(other wantedCapability) bool { return other.Needed }) {
			errs = append(errs, fmt.Errorf("%s: %s: %s uses any %s, and %s the %s %s, without which the first would get none; let both use the same (D-HW-9)", n.at(), n.Identity, w.Entry, w.Type, named[0].Entry, w.Type, named[0].Name))
		}
	}
	return errs
}

// differ finds two entries that do not say the same, with every default applied, and else makes w's entry the one that
// has a `default:`, which nothing takes where a node provides the capability or the deployment needs it.
func (w *wantedCapability) differ(entries []capabilityEntry) (one, other *capabilityEntry, err error) {
	var first spec.Opaque
	var byDefault any
	for i, e := range entries {
		said, err := e.resolved(w.Type)
		if err != nil {
			return nil, nil, err
		}
		value := said["default"]
		// A `default:` is compared by itself, and what is false says no more than what is left out.
		said = maps.Clone(said)
		maps.DeleteFunc(said, func(field string, at any) bool { return field == "default" || at == false })
		if i == 0 {
			first = said
		}
		if !maps.EqualFunc(first, said, reflect.DeepEqual) {
			return &entries[0], &e, nil
		}
		switch {
		case value == nil || w.Provide != nil:
		case one == nil:
			one, byDefault = &e, value
		case !reflect.DeepEqual(byDefault, value):
			return one, &e, nil
		}
	}
	if one != nil {
		w.Entry = *one
	}
	return nil, nil, nil
}

// capabilities are the entries that deployments have under `need:`, `use:` or `provide:`, each with its box and all
// their candies, by what an entry names. One that nothing is granted to has none: it runs nothing, and what a volume is
// from is its content (D-VAL-31, D-VOL-7).
func (l *projectLink) capabilities(under string, deployments ...*linkedNode) map[capability][]capabilityEntry {
	out := map[capability][]capabilityEntry{}
	for _, of := range deployments {
		if of.Project.kinds.Kinds[of.Kind].ungranted {
			continue
		}
		for _, by := range append(slices.Clone(l.stacks[of]), &stackedNode{linkedNode: of}) {
			types := field(by.Resolved, under)
			if types == nil {
				continue
			}
			for word, names := range entries(types) {
				if len(names.Content) == 0 {
					if at := l.writtenWithoutName(by.linkedNode, under, word.Value); at != nil {
						c := capability{Type: word.Value}
						writer, file := l.writerOf(by.linkedNode, at)
						out[c] = append(out[c], capabilityEntry{Of: of, By: by.linkedNode, Writer: writer, File: file, Line: at.Line})
					}
				}
				for name := range entries(names) {
					c := capability{Type: word.Value, Name: name.Value, To: l.targets[name]}
					writer, file := l.writerOf(by.linkedNode, name)
					out[c] = append(out[c], capabilityEntry{Of: of, By: by.linkedNode, Writer: writer, Under: under, Name: name.Value, File: file, Line: name.Line})
				}
			}
		}
	}
	return out
}

// writtenWithoutName is where a node, or a step of its defaults, writes a type under `need:` or `use:` with no name of it,
// when the resolved body has none either. It is nil where something less general takes the type back, and where the type is
// empty only because a null cleared each name (D-DEF-5).
func (l *projectLink) writtenWithoutName(n *linkedNode, under, word string) *yaml.Node {
	var written *yaml.Node
	for _, step := range slices.Backward(append([]*yaml.Node{n.Body}, l.defaultSteps(n)...)) {
		at := field(step, under)
		if at != nil && at.Kind == yaml.MappingNode {
			at = field(at, word)
		}
		switch {
		case at == nil:
		case at.Kind != yaml.MappingNode:
			written = nil
		case len(at.Content) == 0:
			written = at
		}
	}
	return written
}

// writerOf is the node that writes a key of a node's body, or the value of one, and its document: the node itself, or
// what it takes the key from. A `default:` of a project's document counts as written by the node, or by the nearest one
// around it that this project writes, for an instance takes nodes from other projects too. That of the local document is
// written by no node: the host writes it (D-PLUG-5).
func (l *projectLink) writerOf(n *linkedNode, key *yaml.Node) (*linkedNode, string) {
	if written := l.renamed[key]; written != nil {
		key = written
	}
	for at := n; at != nil; at = at.Parent {
		for _, m := range at.made() {
			if writes(m.Body, key) {
				return m, m.File
			}
		}
	}
	for _, candy := range l.stacks[n] {
		for _, m := range candy.made() {
			if writes(m.Body, key) {
				return m, m.File
			}
		}
	}
	home := n
	for home.Project != n.home() {
		home = home.Parent
	}
	for _, doc := range home.Project.Docs {
		if at := doc.Directives["default"]; at != nil && writes(at, key) {
			return home, doc.File
		}
	}
	return nil, l.local.file
}

// writes says whether a key, or the value of one, stands somewhere in a value.
func writes(value, sought *yaml.Node) bool {
	for key, below := range entries(resolved(value)) {
		if key == sought || below == sought || writes(below, sought) {
			return true
		}
	}
	return false
}

// innerNeeds are what a machine needs because of the nodes written inside it: the `host` of the row of each
// one's kind (D-NEST-7). A node that the machine's own driver drives needs nothing of it.
func (n *linkedNode) innerNeeds() map[capability][]capabilityEntry {
	out := map[capability][]capabilityEntry{}
	machine := n.Project.kinds.Kinds[n.Kind]
	if machine.host == nil {
		return out
	}
	for _, name := range slices.Sorted(maps.Keys(n.Placed)) {
		inner := n.Placed[name]
		if inner.IsBeside || slices.Contains(machine.Drive, inner.Kind) {
			continue
		}
		for word, names := range inner.Project.kinds.Kinds[inner.Kind].host { // of the project that writes the inner node (D-REF-6)
			for name, derived := range names {
				c := capability{Type: word, Name: name}
				out[c] = append(out[c], capabilityEntry{Of: n, By: inner, Writer: inner, File: inner.File, Line: inner.Line, Derived: derived})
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
// to bind: the deployment that provides it, the default of a use, or, for a type no node provides, its owner (D-CAP-4).
// A use that has none of them goes without, and d gets it with the node of its stack that has it (D-CAP-1, D-CAP-3).
func (p *loadedProject) capabilitiesOf(n *linkedNode, d *stage.Deployment) error {
	wanted, err := p.wanted(n)
	if err != nil {
		return err
	}
	need, use := map[string]any{}, map[string]any{}
	for _, w := range wanted {
		config, err := w.Entry.resolved(w.Type)
		if err != nil {
			return err
		}
		table := p.tableOf(w.Entry.Writer)
		if !table.bound[w.Type] {
			granted := use
			if w.Needed {
				granted = need
			} else {
				d.Granted = append(d.Granted, stage.Without{Type: spec.Word(w.Type), Name: spec.Text(w.Name), Node: p.refs[w.Entry.By]})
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
			in.Provide = &spec.BindProvide{Node: p.refs[w.To], Config: spec.Opaque{}}
		case w.Provide != nil:
			provided, err := w.Provide.resolved(w.Type)
			if err != nil {
				return err
			}
			in.Provide = &spec.BindProvide{Node: p.refs[w.Provide.Of], Config: provided}
		case table.provided[w.Type] && config["default"] == nil:
			d.Without = append(d.Without, stage.Without{Type: spec.Word(w.Type), Name: spec.Text(w.Name), Node: p.refs[w.Entry.By]})
			continue
		}
		d.Bind = append(d.Bind, stage.Bind{Key: spec.Key("type:" + w.Type), By: p.refs[w.Entry.Writer], Node: p.refs[w.Entry.By], Needed: w.Needed, Input: in})
	}
	// What the deployment needs of a type is any of it, too (D-CAP-6).
	maps.DeleteFunc(use, func(word string, names any) bool { return need[word] != nil && len(names.(map[string]any)) == 0 })
	d.Need, d.Use = need, use
	return nil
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
