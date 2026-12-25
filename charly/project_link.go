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
	Below    []*linkedNode          // the written nodes this one takes fields and nodes from, nearest first (D-DEP-9)
	Taken    bool                   // no document writes it: it stands here because it stands in a source
	Refs     []nodeReference
	Resolved *yaml.Node // the body with every default applied (D-DEF-3)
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

	all     []*linkedNode
	targets map[*yaml.Node]*linkedNode // what each written reference names
	stacks  map[*linkedNode][]*stackedNode
	local   *yaml.Node // the `default:` of the local document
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
	errs = append(errs, l.instances(r.Scopes)...)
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

// instanceSources are the written nodes that the `from:` of a node adds to it.
type instanceSources map[*linkedNode][]*linkedNode

func (s instanceSources) equal(other instanceSources) bool {
	return maps.EqualFunc(s, other, slices.Equal)
}

// instances gives every instance the fields and nodes of its source (D-DEP-9). A node is made of written nodes, the
// more specific first: itself, when a document writes it; those of the same name in what its parent is made of; and
// what the deployment is made of that the first `from:` among all these names.
func (l *projectLink) instances(scopes []*projectScope) []error {
	sources, errs := l.sources(slices.Clone(l.all))
	for _, s := range scopes {
		top := l.Nodes[s.Project]
		for _, name := range slices.Sorted(maps.Keys(top)) {
			errs = append(errs, l.fill(top[name], []*linkedNode{top[name]}, sources))
		}
	}
	return errs
}

// sources follows the `from:` of each written node. What one names can stand in another instance, so all are followed
// again until none changes, or until they are where they were before and have no answer.
func (l *projectLink) sources(written []*linkedNode) (instanceSources, []error) {
	var errs []error
	var known []instanceSources
	for at := (instanceSources{}); ; {
		next, circles := instanceSources{}, map[*linkedNode][]*linkedNode{}
		for _, n := range written {
			next[n] = l.sourceOf(n, at)
			if i := slices.Index(next[n], n); i >= 0 {
				next[n] = next[n][:i]
				circles[n] = append([]*linkedNode{n}, next[n]...)
			}
		}
		if next.equal(at) {
			for _, n := range written {
				if path := circles[n]; path != nil {
					errs = append(errs, circle(path))
					for _, on := range path {
						delete(circles, on)
					}
				}
			}
			return at, errs
		}
		if slices.ContainsFunc(known, next.equal) {
			for _, n := range written {
				if !slices.Equal(next[n], at[n]) {
					errs = append(errs, fmt.Errorf("%s: %s: the node its `from:` names is there only when it is not (D-VAL-3)", n.at(), n.Identity))
				}
			}
			return at, errs
		}
		known = append(known, at)
		at = next
	}
}

// madeOf are the written nodes a node is made of, when own are those of its name.
func madeOf(own []*linkedNode, sources instanceSources) []*linkedNode {
	for _, n := range own {
		if field(n.Body, "from") != nil {
			return append(slices.Clone(own), sources[n]...)
		}
	}
	return own
}

// called are the written nodes of a name inside or beside those a node is made of.
func called(name string, made []*linkedNode) []*linkedNode {
	var own []*linkedNode
	for _, n := range made {
		if in := n.Placed[name]; in != nil && !in.Taken {
			own = append(own, in)
		}
	}
	return own
}

// sourceOf is what the deployment is made of that the `from:` of n names, as far as sources know.
func (l *projectLink) sourceOf(n *linkedNode, sources instanceSources) []*linkedNode {
	from := field(n.Body, "from")
	if from == nil || !n.deployment() {
		return nil
	}
	in, segments, err := locate(n.Project, from.Value)
	if err != nil {
		return nil
	}
	var made []*linkedNode
	for i, segment := range segments {
		own := called(segment, made)
		if top := l.Nodes[in][segment]; i == 0 && top != nil {
			own = []*linkedNode{top}
		}
		made = madeOf(own, sources)
	}
	if len(made) == 0 || !made[0].deployment() {
		return nil
	}
	return made
}

// fill gives n, of whose name own are, a place for every node inside and beside what it is made of. One that is made
// of the same as a node it stands in takes nodes without end (D-VAL-3).
func (l *projectLink) fill(n *linkedNode, own []*linkedNode, sources instanceSources) error {
	n.Below = madeOf(own, sources)
	if !n.Taken {
		n.Below = n.Below[1:]
	}
	for outer := n.Parent; outer != nil; outer = outer.Parent {
		if slices.Equal(outer.made(), n.made()) {
			return fmt.Errorf("%s: %s takes the nodes of %s, in which it stands, without end (D-VAL-3)", n.at(), n.Identity, outer.Identity)
		}
	}
	inside := map[string]bool{}
	for _, m := range n.made() {
		for name, in := range m.Placed {
			inside[name] = inside[name] || !in.Taken
		}
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(inside)) {
		theirs := called(name, n.made())
		if len(theirs) == 0 {
			continue
		}
		ours := n.Placed[name]
		if ours == nil {
			first := theirs[0]
			ours = l.place(&documentNode{Name: name, Kind: first.Kind, File: first.File, Line: first.Line, Body: &yaml.Node{Kind: yaml.MappingNode, Line: first.Line}, forms: first.forms}, first.Project, n)
			ours.IsBeside, ours.Taken = first.IsBeside, true
			n.Placed[name] = ours
		}
		for _, other := range theirs {
			if other.Kind != ours.Kind {
				errs = append(errs, fmt.Errorf("%s: %s is a %s, and in %s, which %s is an instance of, it is a %s", ours.at(), ours.Identity, ours.Kind, other.Parent.Identity, n.Identity, other.Kind))
			}
		}
		errs = append(errs, l.fill(ours, theirs, sources))
	}
	return errors.Join(errs...)
}

// made are the written nodes n is made of, nearest first.
func (n *linkedNode) made() []*linkedNode {
	if n.Taken {
		return n.Below
	}
	return append([]*linkedNode{n}, n.Below...)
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

// locate is the project and the path a reference written in p names: its first segment is a namespace of p, or a node
// of p, and each further one a node inside the one before (D-REF-1).
func locate(p *project, name string) (*project, []string, error) {
	if strings.HasPrefix(name, "@") {
		return nil, nil, errors.New("is a repository, and a reference names a node: write the repository under `import:`, and the node by that namespace (D-REF-1)")
	}
	segments := strings.Split(name, ".")
	imported, ok := p.Imports[segments[0]]
	if !ok {
		return p, segments, nil
	}
	if len(segments) == 1 {
		return nil, nil, errors.New("is a namespace and names no node of it")
	}
	return imported, segments[1:], nil
}

// resolve finds the node a reference written in p names. It never looks elsewhere (D-REF-2).
func (l *projectLink) resolve(p *project, name string) (*linkedNode, error) {
	in, segments, err := locate(p, name)
	if err != nil {
		return nil, err
	}
	at := l.Nodes[in]
	var found *linkedNode
	for _, segment := range segments {
		if found = at[segment]; found == nil {
			return nil, fmt.Errorf("names no node: %s has no %q%s", in.Key, segment, nearest(segment, names(at)))
		}
		at = found.Placed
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
		for _, below := range n.Below {
			if err := visit(below); err != nil {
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
