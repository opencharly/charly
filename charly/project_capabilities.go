package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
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

// wantedCapability is a need or a use of a deployment, what it says, and the one entry that provides it, where a node does.
type wantedCapability struct {
	capability
	Needed  bool
	Entry   capabilityEntry
	Config  spec.Opaque
	Provide *capabilityEntry
}

// wanted are the needs and uses of a deployment, as the defaults chain resolves them from what it, its box and all
// their candies write (D-CAP-6, D-DEF-7), and the needs that the nodes inside it add (D-NEST-7). Those of a type that a
// node provides have the one entry the deployment sees (D-CAP-3). Of a type that the registry or a build binds (§8.3)
// only the uses are here, for one that nothing provides is recorded.
func (l *projectLink) wanted(n *linkedNode) ([]wantedCapability, error) {
	needs, uses, derived := l.capabilities("need", n), l.capabilities("use", n), n.innerNeeds()
	provides := l.capabilities("provide", append(n.sees(), n)...)
	all := maps.Clone(derived)
	for _, written := range []map[capability][]capabilityEntry{uses, needs} {
		for c, entries := range written {
			all[c] = append(slices.Clone(entries), derived[c]...)
		}
	}
	var out []wantedCapability
	var errs []error
	for _, c := range slices.SortedFunc(maps.Keys(all), capability.compare) {
		table := l.tableOf(all[c][0].Writer) // the version of the most specific writer says what the type is (D-DEF-7)
		// The registry or a build binds these, not a realization (§8.3); the load has refused a need of a word nothing serves.
		elsewhere := table.provided[c.Type] && !table.bound[c.Type]
		if elsewhere && (needs[c] != nil || derived[c] != nil) {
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
			case elsewhere: // two nodes of one stack may each set one parameter (DESIGN 8.3)
			case len(seen) > 1:
				errs = append(errs, fmt.Errorf("%s: %s: two nodes it sees provide the %s %s: %s, and %s (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, seen[0], seen[1]))
			case w.Needed && w.Provide == nil:
				errs = append(errs, fmt.Errorf("%s: %s: no node provides the %s %s, which %s needs; a deployment sees what its own box and candies provide, the deployments around it and those beside it (D-CAP-3)", n.at(), n.Identity, c.Type, c.Name, w.Entry))
			}
		}
		config, err := configOf(c.Type, all[c])
		if err != nil {
			return nil, err
		}
		w.Config = config
		out = append(out, w)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// configOf is what the entries of one capability of a deployment say: the written one, with every default applied, and below
// it what its inner nodes derive. Those merge as any other values do (D-DEF-3), a later inner node by name over an
// earlier one, and a `false` says no more than a field that is left out.
func configOf(word string, entries []capabilityEntry) (spec.Opaque, error) {
	var derived spec.Opaque
	for _, e := range entries {
		switch {
		case e.Derived == nil:
		case derived == nil:
			derived = maps.Clone(e.Derived)
		default:
			for field, value := range e.Derived {
				if value != false {
					derived[field] = value
				}
			}
		}
	}
	if entries[0].Derived != nil {
		return derived, nil
	}
	config, written, err := entries[0].resolved(word)
	if err != nil || derived == nil {
		return config, err
	}
	config = maps.Clone(config)
	for field, value := range derived {
		if _, ok := written[field]; !ok {
			config[field] = value
		}
	}
	return config, nil
}

// capabilities are the entries that deployments have under `need:`, `use:` or `provide:`, by what an entry names. The
// resolved body of a deployment has those of its box and of all their candies (D-DEF-7). One that nothing is granted to
// has what its own body writes: what a volume is from is its content (D-VOL-7), and a document's `default:` holds
// fields of a `pod` or `vm` (D-DEF-2).
func (l *projectLink) capabilities(under string, deployments ...*linkedNode) map[capability][]capabilityEntry {
	out := map[capability][]capabilityEntry{}
	for _, of := range deployments {
		ungranted := of.Project.kinds.Kinds[of.Kind].ungranted
		types := field(of.Resolved, under)
		if types == nil {
			continue
		}
		entry := func(at *yaml.Node, c capability, under, name string) {
			writer, file := l.writerOf(of, at)
			by := l.holder(of, at)
			if ungranted && (writer != of || !l.writesItself(of, at)) {
				return
			}
			out[c] = append(out[c], capabilityEntry{Of: of, By: by, Writer: writer, Under: under, Name: name, File: file, Line: at.Line})
		}
		for word, names := range entries(types) {
			if len(names.Content) == 0 {
				if at := l.writtenWithoutName(of, under, word.Value); at != nil {
					entry(at, capability{Type: word.Value}, "", "")
				}
			}
			for name := range entries(names) {
				entry(name, capability{Type: word.Value, Name: name.Value, To: l.targets[name]}, under, name.Value)
			}
		}
	}
	return out
}

// writesItself says whether an entry stands in the own body of a node.
func (l *projectLink) writesItself(n *linkedNode, key *yaml.Node) bool {
	if written := l.renamed[key]; written != nil {
		key = written
	}
	return writes(capabilitiesWritten(n.Body), key)
}

// holder is the node of the stack of a deployment that writes an entry in its own body, or the deployment itself.
func (l *projectLink) holder(of *linkedNode, key *yaml.Node) *linkedNode {
	if written := l.renamed[key]; written != nil { // the load's name of a referenced node stands for the written key
		key = written
	}
	for _, s := range l.stacks[of] {
		for _, m := range s.made() {
			if writes(capabilitiesWritten(m.Body), key) {
				return s.linkedNode
			}
		}
	}
	return of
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
			if len(names) == 0 { // written without a name: any entry of the type
				names = map[string]map[string]any{"": {}}
			}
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
		config := w.Config
		table := p.tableOf(w.Entry.Writer)
		if table.provided[w.Type] && !table.bound[w.Type] {
			if !p.hasElsewhere(n, w) {
				d.Without = append(d.Without, stage.Without{Type: spec.Word(w.Type), Name: spec.Text(w.Name), Node: p.refs[w.Entry.By]})
			}
			continue
		}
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
			provided, _, err := w.Provide.resolved(w.Type)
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

// hasElsewhere says whether a use of a type that no realization binds has something: a parameter a value from its
// reference or its default, any other type a plugin that serves its word in the project of its writer (D-CAP-3,
// D-API-2).
func (p *loadedProject) hasElsewhere(n *linkedNode, w wantedCapability) bool {
	if w.Type == "parameter" {
		return w.Provide != nil || w.Config["default"] != nil
	}
	of := n.Project
	if w.Entry.Writer != nil {
		of = w.Entry.Writer.Project
	}
	_, err := p.servingIn(of, spec.Key(w.Type+":"+w.Name))
	return err == nil
}

// resolved is an entry with every default applied, those of the schema too (D-DEF-3), and as it is written.
func (e capabilityEntry) resolved(word string) (config, written spec.Opaque, err error) {
	body, err := e.Of.body()
	if err != nil {
		return nil, nil, err
	}
	types, _ := body.Value[e.Under].(map[string]any)
	names, _ := types[word].(map[string]any)
	config, _ = names[e.Name].(map[string]any)
	if at := field(field(field(e.Of.Resolved, e.Under), word), e.Name); at != nil {
		value, err := plain(at)
		if err != nil {
			return nil, nil, err
		}
		written, _ = value.(map[string]any)
	}
	return config, written, nil
}
