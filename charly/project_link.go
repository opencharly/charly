package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// linkedNode is a node of a load with the nodes it names.
type linkedNode struct {
	*documentNode
	Identity string // its dotted path in its project (D-NEST-4)
	Project  *project
	Parent   *linkedNode // the node it is written in or beside; nil at the top
	IsBeside bool
	Plugin   servingPlugin          // serves its kind (D-PLUG-8)
	Placed   map[string]*linkedNode // the nodes inside and beside it
	Origin   *linkedNode            // the node of the instance's source this one stands in for (D-DEP-9)
	Refs     []nodeReference
	Resolved *yaml.Node // the body with every default applied (D-DEF-3)

	adopted bool
}

// nodeReference is one written reference and the node it names.
type nodeReference struct {
	Name string
	Line int
	To   *linkedNode
}

// kind is the word a reference attribute knows the node by: a candy with `from:` is a box (DESIGN pattern S9).
func (n *linkedNode) kind() string {
	if n.Kind == defaultKind && field(n.Body, "from") != nil {
		return "box"
	}
	return n.Kind
}

// word is the word of the kind's registry key: what a document writes, less the namespace of a plugin outside
// the first-party set (D-PLUG-7).
func (n *linkedNode) word() spec.Word {
	return spec.Word(n.Kind[strings.LastIndexByte(n.Kind, '.')+1:])
}

func (n *linkedNode) at() string { return fmt.Sprintf("%s:%d", n.File, n.Line) }

// projectLink is the linked load: every node by project and identity, and all of them in an order that
// has each node after the ones it references (the heading "Linking").
type projectLink struct {
	Nodes map[*project]map[string]*linkedNode // the top-level nodes
	Order []*linkedNode

	all      []*linkedNode
	targets  map[*yaml.Node]*linkedNode // what each written reference names
	adopting []*linkedNode              // the instances that take the nodes of their source, each for the one before
	stacks   map[*linkedNode][]*stackedNode
	local    *yaml.Node // the `default:` of the local document
}

// link connects every reference of the parsed projects to the node it names, and refuses one that names
// nothing, a node of a kind its field does not take, or a node that needs it in turn (D-VAL-2, D-VAL-3).
// Then it resolves the fields of every node along the defaults chain; local is the local document's step.
func (r *projectRegistry) link(local *yaml.Node) (*projectLink, error) {
	l := &projectLink{Nodes: map[*project]map[string]*linkedNode{}, targets: map[*yaml.Node]*linkedNode{}, stacks: map[*linkedNode][]*stackedNode{}, local: local}
	var errs []error
	for _, s := range r.Scopes {
		top := map[string]*linkedNode{}
		l.Nodes[s.Project] = top
		for _, doc := range s.Project.Docs {
			for _, n := range doc.Nodes {
				if _, ok := s.Project.Imports[n.Name]; ok {
					errs = append(errs, fmt.Errorf("%s:%d: %q is a namespace of `import:` too (D-VAL-4)", n.File, n.Line, n.Name))
				}
				top[n.Name] = l.place(n, s.Project, nil)
			}
		}
	}
	for _, n := range slices.Clone(l.all) {
		if err := l.adopt(n); err != nil {
			errs = append(errs, err)
		}
	}
	for _, n := range l.all {
		n.Refs = l.references(n, n.Body, func(ref *yaml.Node, kinds []string) (*linkedNode, error) {
			to, err := l.resolve(n.Project, ref.Value)
			if err == nil && !slices.Contains(kinds, to.kind()) {
				err = fmt.Errorf("is of the kind %s, and this field names %s", to.kind(), strings.Join(kinds, " or "))
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s:%d: %s: %q %w", n.File, ref.Line, n.Identity, ref.Value, err))
			}
			return to, err
		})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if err := l.order(); err != nil {
		return nil, err
	}
	if err := l.stack(); err != nil {
		return nil, err
	}
	for _, n := range l.all {
		n.Resolved = l.withDefaults(n)
		n.Refs = l.references(n, n.Resolved, func(ref *yaml.Node, _ []string) (*linkedNode, error) { return l.targets[ref], nil })
	}
	return l, l.order()
}

// references are the references a body of n holds, find saying what node each one names.
func (l *projectLink) references(n *linkedNode, body *yaml.Node, find func(ref *yaml.Node, kinds []string) (*linkedNode, error)) []nodeReference {
	var refs []nodeReference
	w := schemaWalk{table: n.Project.kinds, reference: func(ref *yaml.Node, kinds []string) {
		if to, err := find(ref, kinds); err == nil && to != nil {
			l.targets[ref] = to
			refs = append(refs, nodeReference{Name: ref.Value, Line: ref.Line, To: to})
		}
	}}
	w.mapping(body, n.forms)
	return refs
}

func (n *linkedNode) deployment() bool { return n.Project.kinds.Kinds[n.Kind].Deployment }

// place links a node and those written inside and beside it to their places.
func (l *projectLink) place(n *documentNode, p *project, parent *linkedNode) *linkedNode {
	out := &linkedNode{documentNode: n, Identity: n.Name, Project: p, Parent: parent, Placed: map[string]*linkedNode{}}
	if parent != nil {
		out.Identity = parent.Identity + "." + n.Name
	}
	l.all = append(l.all, out)
	for _, inner := range n.Inner {
		out.Placed[inner.Name] = l.place(inner, p, out)
	}
	for _, beside := range n.Beside {
		out.Placed[beside.Name] = l.place(beside, p, out)
		out.Placed[beside.Name].IsBeside = true
	}
	return out
}

// adopt gives an instance the nodes inside and beside its source (D-DEP-9). One the instance writes
// itself stands in for the source's, whose fields it then takes as defaults.
func (l *projectLink) adopt(n *linkedNode) error {
	if n.adopted || !n.deployment() {
		return nil
	}
	n.adopted = true
	source := n.Origin
	if source == nil {
		if ref := field(n.Body, "from"); ref != nil {
			if to, err := l.resolve(n.Project, ref.Value); err == nil && to.deployment() {
				source = to
			}
		}
	}
	if source == nil || source == n {
		return nil
	}
	l.adopting = append(l.adopting, n)
	defer func() { l.adopting = l.adopting[:len(l.adopting)-1] }()
	if i := slices.Index(l.adopting, source); i >= 0 {
		return circle(l.adopting[i:])
	}
	if err := l.adopt(source); err != nil {
		return err
	}
	n.Origin = source
	for _, name := range slices.Sorted(maps.Keys(source.Placed)) {
		theirs := source.Placed[name]
		ours := n.Placed[name]
		if ours == nil {
			ours = l.place(&documentNode{Name: name, Kind: theirs.Kind, File: theirs.File, Line: theirs.Line, Body: &yaml.Node{Kind: yaml.MappingNode, Line: theirs.Line}, forms: theirs.Project.kinds.Kinds[theirs.Kind].forms}, theirs.Project, n)
			ours.IsBeside = theirs.IsBeside
			n.Placed[name] = ours
		}
		ours.Origin = theirs
		if ours.Kind != theirs.Kind {
			return fmt.Errorf("%s: %s is a %s, and in %s, which %s is an instance of, it is a %s", ours.at(), ours.Identity, ours.Kind, source.Identity, n.Identity, theirs.Kind)
		}
	}
	// Each of these may be from another one, so all of them stand in their place first.
	for _, name := range slices.Sorted(maps.Keys(source.Placed)) {
		if err := l.adopt(n.Placed[name]); err != nil {
			return err
		}
	}
	return nil
}

// field is the value a mapping writes for a key, or nil.
func field(n *yaml.Node, name string) *yaml.Node {
	if n = resolved(n); n != nil {
		for key, value := range entries(n) {
			if key.Value == name {
				return resolved(value)
			}
		}
	}
	return nil
}

// resolve finds the node a reference written in p names: its first segment is a namespace of p, or a node
// of p, and each further one a node inside the one before (D-REF-1). It never looks elsewhere (D-REF-2).
func (l *projectLink) resolve(p *project, name string) (*linkedNode, error) {
	if strings.HasPrefix(name, "@") {
		return nil, errors.New("is a repository, and a reference names a node: write the repository under `import:`, and the node by that namespace (D-REF-1)")
	}
	segments := strings.Split(name, ".")
	in := p
	if imported, ok := p.Imports[segments[0]]; ok {
		if len(segments) == 1 {
			return nil, errors.New("is a namespace and names no node of it")
		}
		in, segments = imported, segments[1:]
	}
	at := l.Nodes[in]
	var found *linkedNode
	for _, segment := range segments {
		if found != nil {
			if err := l.adopt(found); err != nil {
				return nil, err
			}
			at = found.Placed
		}
		if found = at[segment]; found == nil {
			return nil, fmt.Errorf("names no node: %s has no %q%s", in.Key, segment, nearest(segment, names(at)))
		}
	}
	return found, nil
}

func names[T any](m map[string]T) map[string]bool {
	out := make(map[string]bool, len(m))
	for name := range m {
		out[name] = true
	}
	return out
}

// circle is the error of nodes that each reference the next, and the last one the first (D-VAL-3).
func circle(path []*linkedNode) error {
	steps := make([]string, len(path)+1)
	for i := range steps {
		n := path[i%len(path)]
		steps[i] = fmt.Sprintf("%s (%s)", n.Identity, n.at())
	}
	return fmt.Errorf("the references form a circle: %s", strings.Join(steps, " -> "))
}

// order sorts the nodes so that each comes after those it references, and otherwise as they are written.
func (l *projectLink) order() error {
	l.Order = nil
	const onPath, done = 1, 2
	state := map[*linkedNode]int{}
	var path []*linkedNode
	var visit func(n *linkedNode) error
	visit = func(n *linkedNode) error {
		switch state[n] {
		case done:
			return nil
		case onPath:
			return circle(path[slices.Index(path, n):])
		}
		state[n] = onPath
		path = append(path, n)
		if n.Origin != nil {
			if err := visit(n.Origin); err != nil {
				return err
			}
		}
		for _, ref := range n.Refs {
			if err := visit(ref.To); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[n] = done
		l.Order = append(l.Order, n)
		return nil
	}
	for _, n := range l.all {
		if err := visit(n); err != nil {
			return err
		}
	}
	return nil
}
