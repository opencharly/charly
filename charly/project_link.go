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

	sourced bool // Origin is known
	adopted bool // the node has what it takes from its source, or is in error
}

// question is one step of finding the nodes an instance takes from its source: which node that is, or which one has
// the name child there, or, with all, every node inside and beside it.
type question struct {
	node  *linkedNode
	child string
	all   bool
}

// instanceError is an error of the nodes an instance takes. It stands for itself: a reference on the way to it names
// what it should.
type instanceError struct{ error }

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

// isIn says whether n is the node outer, or stands inside or beside it.
func (n *linkedNode) isIn(outer *linkedNode) bool {
	return n != nil && (n == outer || n.Parent.isIn(outer))
}

func (n *linkedNode) at() string { return fmt.Sprintf("%s:%d", n.File, n.Line) }

// projectLink is the linked load: every node by project and identity, and all of them in an order that
// has each node after the ones it references (the heading "Linking").
type projectLink struct {
	Nodes map[*project]map[string]*linkedNode // the top-level nodes
	Order []*linkedNode

	all     []*linkedNode
	targets map[*yaml.Node]*linkedNode // what each written reference names
	asked   []question                 // the open questions, each asked for the one before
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
	for _, n := range slices.Clone(l.all) {
		if err := l.adopt(n); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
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

// ask opens a question. One that is open is asked for its own answer: the nodes form a circle (D-VAL-3).
func (l *projectLink) ask(q question) (end func(), err error) {
	if i := slices.Index(l.asked, q); i >= 0 {
		var path []*linkedNode
		for _, open := range l.asked[i:] {
			if len(path) == 0 || path[len(path)-1] != open.node {
				path = append(path, open.node)
			}
		}
		if len(path) > 1 && path[len(path)-1] == path[0] {
			path = path[:len(path)-1]
		}
		return nil, instanceError{circle(path)}
	}
	l.asked = append(l.asked, q)
	return func() { l.asked = l.asked[:len(l.asked)-1] }, nil
}

// source is the node n takes fields and nodes from, or nil (D-DEP-9): in an instance the node of the same name in the
// source of the instance, and otherwise the deployment its `from:` names.
func (l *projectLink) source(n *linkedNode) (*linkedNode, error) {
	if n.sourced {
		return n.Origin, nil
	}
	end, err := l.ask(question{node: n})
	if err != nil {
		return nil, err
	}
	defer end()
	var source *linkedNode
	if n.Parent != nil {
		above, err := l.source(n.Parent)
		if err != nil {
			return nil, err
		}
		if above.isIn(n) {
			// The instance is of a node inside it. What that one takes hangs on the answer, what it writes does not.
			source = above.Placed[n.Name]
		} else if above != nil {
			if source, err = l.child(above, n.Name); err != nil {
				return nil, err
			}
		}
		if source != nil && source.Kind != n.Kind {
			return nil, instanceError{fmt.Errorf("%s: %s is a %s, and in %s, which %s is an instance of, it is a %s", n.at(), n.Identity, n.Kind, above.Identity, n.Parent.Identity, source.Kind)}
		}
	}
	if from := field(n.Body, "from"); source == nil && from != nil && n.deployment() {
		to, err := l.resolve(n.Project, from.Value)
		if errors.As(err, new(instanceError)) {
			return nil, err
		}
		if err == nil && to.deployment() {
			source = to
		}
	}
	n.Origin, n.sourced = source, true
	return source, nil
}

// child is the node called name inside or beside n, or nil. One that n takes from its source gets a place in n.
func (l *projectLink) child(n *linkedNode, name string) (*linkedNode, error) {
	if own := n.Placed[name]; own != nil {
		return own, nil
	}
	end, err := l.ask(question{node: n, child: name})
	if err != nil {
		return nil, err
	}
	defer end()
	source, err := l.source(n)
	if err != nil || source == nil {
		return nil, err
	}
	theirs, err := l.child(source, name)
	if err != nil || theirs == nil {
		return nil, err
	}
	ours := l.place(&documentNode{Name: name, Kind: theirs.Kind, File: theirs.File, Line: theirs.Line, Body: &yaml.Node{Kind: yaml.MappingNode, Line: theirs.Line}, forms: theirs.Project.kinds.Kinds[theirs.Kind].forms}, theirs.Project, n)
	ours.IsBeside, ours.Origin, ours.sourced = theirs.IsBeside, theirs, true
	n.Placed[name] = ours
	return ours, nil
}

// adopt gives n, and every node inside and beside it, all it takes from its source (D-DEP-9).
func (l *projectLink) adopt(n *linkedNode) error {
	end, err := l.ask(question{node: n, all: true})
	if err != nil {
		return err
	}
	defer end()
	if n.adopted {
		return nil
	}
	n.adopted = true
	source, err := l.source(n)
	if err != nil {
		return err
	}
	if source != nil {
		if err := l.adopt(source); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(source.Placed)) {
			if _, err := l.child(n, name); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(n.Placed)) {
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
	found := l.Nodes[in][segments[0]]
	if found == nil {
		return nil, noNode(in, segments[0], names(l.Nodes[in]))
	}
	for _, segment := range segments[1:] {
		inner, err := l.child(found, segment)
		if err != nil {
			return nil, err
		}
		if inner == nil {
			there := map[string]bool{}
			for at := found; at != nil; at = at.Origin {
				maps.Copy(there, names(at.Placed))
			}
			return nil, noNode(in, segment, there)
		}
		found = inner
	}
	return found, nil
}

func noNode(p *project, name string, there map[string]bool) error {
	return fmt.Errorf("names no node: %s has no %q%s", p.Key, name, nearest(name, there))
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
