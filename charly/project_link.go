package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"cuelang.org/go/cue"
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
	Same     []*linkedNode          // the written nodes of its name in what its parent is made of, nearest first (D-DEP-9)
	Source   []*linkedNode          // the written nodes its source is made of, nearest first
	Taken    bool                   // no document writes it: it stands here because it stands in a source
	Refs     []nodeReference
	Resolved *yaml.Node                         // the body with every default applied (D-DEF-3)
	own      *yaml.Node                         // Resolved without the lent entries
	lent     []lentEntry                        // those that the schema of another project judges
	given    map[*yaml.Node]map[*yaml.Node]bool // by the key of an entry, its parts from a step of another version
	cleared  [][]string                         // the places of an explicit null that cleared a field (D-DEF-5)
	composed *yaml.Node                         // the body with every default merged, before entry defaults expand
}

// nodeReference is one written reference and the node it names.
type nodeReference struct {
	Name string
	Line int
	To   *linkedNode
}

// kind is the word a reference attribute knows the node by: a candy with `from:` is a box (DESIGN pattern S9).
func (n *linkedNode) kind() string { return kindOf(n.made()) }

// kindOf is the kind of what is made of these written nodes.
func kindOf(made []*linkedNode) string {
	if made[0].Kind == defaultKind && instanceIn(made) != nil {
		return "box"
	}
	return made[0].Kind
}

// word is the word of the kind's registry key: what a document writes, less the namespace of a plugin outside
// the first-party set (D-PLUG-7).
func (n *linkedNode) word() spec.Word {
	return bareWord(n.Kind)
}

// bareWord is a word as its registry key has it.
func bareWord(written string) spec.Word {
	return spec.Word(written[strings.LastIndexByte(written, '.')+1:])
}

func (n *linkedNode) at() string { return fmt.Sprintf("%s:%d", n.File, n.Line) }

// projectLink is the linked load: every node by project and identity, and all of them in an order that
// has each node after the ones it references (DESIGN's heading "Linking").
type projectLink struct {
	Nodes map[*project]map[string]*linkedNode // the top-level nodes
	Order []*linkedNode

	all      []*linkedNode
	scopes   map[*project]*projectScope
	targets  map[*yaml.Node]*linkedNode // what each written reference names
	renamed  map[*yaml.Node]*yaml.Node  // by a key of a merged body, the written one that it stands for
	sources  instanceSources
	open     map[*linkedNode]bool // the nodes whose source has no answer, and those that take from one
	stacks   map[*linkedNode][]*stackedNode
	local    hostStep
	implicit []*linkedNode // the inner volumes of the mounts that name none (D-VOL-2)
}

// link connects every reference of the parsed projects to the node it names, and refuses one that names
// nothing, a node of a kind its field does not take, or a node that needs it in turn (D-VAL-2, D-VAL-3).
// Then it resolves the fields of every node along the defaults chain; local is the step of the local document.
func (r *projectRegistry) link(local hostStep) (*projectLink, error) {
	l := &projectLink{Nodes: map[*project]map[string]*linkedNode{}, scopes: map[*project]*projectScope{}, targets: map[*yaml.Node]*linkedNode{}, renamed: map[*yaml.Node]*yaml.Node{}, stacks: map[*linkedNode][]*stackedNode{}, local: local}
	var errs []error
	for _, s := range r.Scopes {
		top := map[string]*linkedNode{}
		l.Nodes[s.Project], l.scopes[s.Project] = top, s
		for _, doc := range s.Project.Docs {
			for _, n := range doc.Nodes {
				if _, ok := s.Project.Imports[n.Name]; ok {
					errs = append(errs, fmt.Errorf("%s:%d: %q is a namespace of `import:` too (D-VAL-4)", n.File, n.Line, n.Name))
				}
				top[n.Name] = l.place(n, s.Project, nil)
			}
		}
	}
	unplaced := l.instances(r.Scopes)
	errs = append(errs, unplaced...)
	// name finds what a reference names, of what p writes in file, and says of whom an error is.
	name := func(p *project, file, of string) func(*yaml.Node, []string) (*linkedNode, error) {
		return func(ref *yaml.Node, kinds []string) (*linkedNode, error) {
			to, err := l.name(p, ref.Value, kinds, len(unplaced) > 0)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s:%d: %s: %q %w", file, ref.Line, of, ref.Value, err))
			}
			return to, err
		}
	}
	for _, n := range l.all {
		n.Refs = l.references(func(w schemaWalk) {
			w.table = n.Project.kinds
			w.mapping(n.Body, n.forms)
		}, name(n.Project, n.File, n.Identity))
	}
	for _, s := range r.Scopes { // a `default:` names nodes of the project that writes it
		for _, doc := range s.Project.Docs {
			find, kinds := name(s.Project, doc.File, "default"), s.Project.kinds
			w := schemaWalk{table: kinds, reference: func(ref *yaml.Node, of []string) {
				l.targets[ref], _ = find(ref, of) // find keeps the error
			}}
			if at := doc.Directives["default"]; at != nil {
				w.value(at, shapesOf(fieldsOf([]cue.Value{kinds.document}, "default")))
			}
		}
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
	for _, deployments := range []bool{false, true} { // a deployment reads what the candies of its stack say
		for _, n := range l.all {
			if n.deployment() == deployments {
				n.Resolved = l.withDefaults(n)
				n.Refs = l.references(n.walk, func(ref *yaml.Node, _ []string) (*linkedNode, error) { return l.targets[ref], nil })
			}
		}
	}
	if err := l.implicitVolumes(); err != nil {
		return nil, err
	}
	return l, l.order()
}

// ref is the name of a node in this load: its namespaces and its identity.
func (l *projectLink) ref(n *linkedNode) spec.Ref {
	return spec.Ref(strings.Join(append(namesOf(l.scopes[n.home()].Namespace), n.Identity), "."))
}

// name is the node that a reference written in p names, of one of kinds. It is nil without an error where the answer is
// still to come: a volume that `deploy add` writes, or a node whose instance has an error of its own (unplaced).
func (l *projectLink) name(p *project, ref string, kinds []string, unplaced bool) (*linkedNode, error) {
	var kind string
	to, err := l.resolve(p, ref)
	if err == nil {
		kind = to.kind()
	}
	if unplaced {
		// No instance has its nodes in place. What is written still says whether the node is there, and its kind.
		same, through := l.written(p, ref)
		if slices.ContainsFunc(through, l.unknown) {
			// The circle, or the `from:` without an answer, is reported itself. This reference is judged once that is fixed.
			return nil, nil
		}
		if len(same) > 0 {
			to, err, kind = same[0], nil, kindOf(l.madeOf(same))
		}
	}
	if err != nil && mayBeUnwritten(p, ref, kinds) {
		return nil, nil
	}
	if err == nil && !slices.Contains(kinds, kind) {
		err = fmt.Errorf("is of the kind %s, and this field names %s", kind, strings.Join(kinds, " or "))
	}
	return to, err
}

// references are the references a body holds, walk going through it and find saying what node each one names.
func (l *projectLink) references(walk func(schemaWalk), find func(ref *yaml.Node, kinds []string) (*linkedNode, error)) []nodeReference {
	var refs []nodeReference
	walk(schemaWalk{reference: func(ref *yaml.Node, kinds []string) {
		if to, err := find(ref, kinds); err == nil && to != nil {
			l.targets[ref] = to
			refs = append(refs, nodeReference{Name: ref.Value, Line: ref.Line, To: to})
		}
	}})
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
	errs := l.follow(slices.Clone(l.all))
	var tops []*linkedNode
	for _, s := range scopes {
		top := l.Nodes[s.Project]
		for _, name := range slices.Sorted(maps.Keys(top)) {
			tops = append(tops, top[name])
		}
	}
	if errs = append(errs, l.contents(tops)...); len(errs) == 0 {
		for _, n := range tops {
			l.fill(n, nil)
		}
	}
	return errs
}

// follow finds the source of each written node. What a `from:` names can stand in another instance, so all are
// followed again until none changes. When they come back to where they were, the answers depend on
// each other without end.
func (l *projectLink) follow(written []*linkedNode) []error {
	l.sources, l.open = instanceSources{}, map[*linkedNode]bool{}
	for known := []instanceSources(nil); ; known = append(known, l.sources) {
		next := instanceSources{}
		for _, n := range written {
			next[n] = l.madeOf(l.named(n))
		}
		if next.equal(l.sources) {
			return l.circles(written)
		}
		if i := slices.IndexFunc(known, next.equal); i >= 0 {
			return append([]error{l.contradiction(written, append(known[i:], l.sources))}, l.circles(written)...)
		}
		l.sources = next
	}
}

// circles are the errors of the nodes that are made of themselves (D-VAL-3): following the sources of a node comes to one
// it has passed. A node is in one of them at most.
func (l *projectLink) circles(written []*linkedNode) []error {
	var errs []error
	reported := map[*linkedNode]bool{}
	for _, n := range written {
		for path := []*linkedNode{n}; n != nil && !reported[n] && !l.open[n]; path = append(path, n) {
			same := l.named(n)
			if i := slices.IndexFunc(path, func(on *linkedNode) bool { return slices.Contains(same, on) }); i >= 0 {
				errs = append(errs, circle(path[i:]))
				for _, on := range path[i:] {
					reported[on] = true
				}
				break
			}
			n = instanceIn(same)
		}
	}
	return errs
}

// contradiction is the error of the nodes whose source never settles; rounds are the answers that come again and again.
func (l *projectLink) contradiction(written []*linkedNode, rounds []instanceSources) error {
	needs := map[*linkedNode][]*linkedNode{}
	first := instanceSources{}
	for i := range rounds {
		l.sources = rounds[i]
		for _, n := range written {
			named := l.named(n)
			if i == 0 {
				first[n] = named
			}
			l.open[n] = l.open[n] || !slices.Equal(l.sources[n], rounds[0][n]) || !slices.Equal(named, first[n])
			if from := field(n.Body, "from"); from != nil {
				same, through := l.written(n.Project, from.Value)
				needs[n] = append(append(needs[n], through...), instanceIn(same))
			}
		}
	}
	// A node no other one needs only follows the rest.
	among := slices.DeleteFunc(slices.Clone(written), func(n *linkedNode) bool { return !l.open[n] })
	for before := 0; before != len(among); {
		before = len(among)
		needed := map[*linkedNode]bool{}
		for _, n := range among {
			for _, other := range needs[n] {
				needed[other] = true
			}
		}
		among = slices.DeleteFunc(among, func(n *linkedNode) bool { return !needed[n] })
	}
	return fmt.Errorf("what the `from:` of these nodes names depends on itself (D-VAL-3): %s", places(among, ", "))
}

// unknown says whether the source of n has no answer, or a circle in it.
func (l *projectLink) unknown(n *linkedNode) bool {
	return l.open[n] || slices.ContainsFunc(l.sources[n], func(on *linkedNode) bool { return slices.Contains(l.sources[on], on) })
}

// instanceIn is the first of the nodes with a `from:`, the one that says what they are an instance of, or nil.
func instanceIn(nodes []*linkedNode) *linkedNode {
	if i := slices.IndexFunc(nodes, func(n *linkedNode) bool { return field(n.Body, "from") != nil }); i >= 0 {
		return nodes[i]
	}
	return nil
}

// madeOf are the written nodes a node is made of, when same are those of its name. Each is there once, at its nearest
// place, because a farther one adds nothing.
func (l *projectLink) madeOf(same []*linkedNode) []*linkedNode {
	var made []*linkedNode
	for _, n := range slices.Concat(same, l.sources[instanceIn(same)]) {
		if !slices.Contains(made, n) {
			made = append(made, n)
		}
	}
	return made
}

// called are the written nodes of each name inside and beside those a node is made of.
func called(made []*linkedNode) map[string][]*linkedNode {
	out := map[string][]*linkedNode{}
	for _, n := range made {
		for name, in := range n.Placed {
			if !in.Taken {
				out[name] = append(out[name], in)
			}
		}
	}
	return out
}

// written are the written nodes of the name a reference in p gives, as far as the sources are known, and the nodes
// whose `from:` led to them.
func (l *projectLink) written(p *project, ref string) (same, through []*linkedNode) {
	in, segments, err := locate(p, ref)
	if err != nil {
		return nil, nil
	}
	if top := l.Nodes[in][segments[0]]; top != nil {
		same = []*linkedNode{top}
	}
	for _, segment := range segments[1:] {
		if on := instanceIn(same); on != nil {
			through = append(through, on)
		}
		same = called(l.madeOf(same))[segment]
	}
	return same, through
}

// named are the written nodes of the deployment that the `from:` of n names.
func (l *projectLink) named(n *linkedNode) []*linkedNode {
	from := field(n.Body, "from")
	if from == nil || !n.deployment() {
		return nil
	}
	same, _ := l.written(n.Project, from.Value)
	if len(same) == 0 || !same[0].deployment() {
		return nil
	}
	return same
}

// contents checks what stands inside and beside each node whose source is known, before any instance gets it. What stands there depends only
// on what a node is made of, so that is looked at once, however many nodes are made of it. It refuses a node of
// another kind than the one it takes from, and an instance that would hold itself (D-VAL-3).
func (l *projectLink) contents(tops []*linkedNode) []error {
	const onPath, done = 1, 2
	var errs []error
	state := map[string]int{}
	reported := map[[2]*linkedNode]bool{}
	var path [][]*linkedNode
	var visit func(made []*linkedNode)
	visit = func(made []*linkedNode) {
		key := fmt.Sprint(made)
		switch state[key] {
		case done:
			return
		case onPath:
			var holds []*linkedNode
			for _, on := range path[slices.IndexFunc(path, func(on []*linkedNode) bool { return slices.Equal(on, made) }):] {
				if n := instanceIn(on); n != nil {
					holds = append(holds, n)
				}
			}
			if !slices.ContainsFunc(holds, func(n *linkedNode) bool { return reported[[2]*linkedNode{n}] }) {
				errs = append(errs, fmt.Errorf("an instance would hold itself without end (D-VAL-3): %s", places(append(holds, holds[0]), " -> ")))
			}
			for _, n := range holds {
				reported[[2]*linkedNode{n}] = true
			}
			return
		}
		state[key] = onPath
		path = append(path, made)
		inside := called(made)
		for _, name := range slices.Sorted(maps.Keys(inside)) {
			same := inside[name]
			for i, other := range same[1:] {
				if n := same[i]; n.Kind != other.Kind && !reported[[2]*linkedNode{n, other}] {
					reported[[2]*linkedNode{n, other}] = true
					errs = append(errs, fmt.Errorf("%s: %s is a %s, and takes from %s (%s), a %s", n.at(), n.Identity, n.Kind, other.Identity, other.at(), other.Kind))
				}
			}
			if !l.open[instanceIn(same)] {
				visit(l.madeOf(same))
			}
		}
		path = path[:len(path)-1]
		state[key] = done
	}
	for _, n := range tops {
		if !l.open[instanceIn([]*linkedNode{n})] {
			visit(l.madeOf([]*linkedNode{n}))
		}
	}
	return errs
}

// fill puts a node into n for each one that stands inside or beside what n is made of; same are the written nodes of its
// name in what its parent is made of.
func (l *projectLink) fill(n *linkedNode, same []*linkedNode) {
	n.Same = same
	n.Source = l.madeOf(n.made())[len(n.made()):]
	inside := called(n.made())
	for _, name := range slices.Sorted(maps.Keys(inside)) {
		theirs := inside[name]
		ours := n.Placed[name]
		if ours == nil {
			first := theirs[0]
			ours = l.place(&documentNode{Name: name, Kind: first.Kind, File: first.File, Line: first.Line, Body: &yaml.Node{Kind: yaml.MappingNode, Line: first.Line}, forms: first.forms}, first.Project, n)
			ours.IsBeside, ours.Taken = first.IsBeside, true
			n.Placed[name] = ours
		} else {
			theirs = theirs[1:]
		}
		l.fill(ours, theirs)
	}
}

// home is the project a node stands in, and has its name in: that of the outermost node around it, for a node that an
// instance takes from its source is one of the instance. Project is where its content is written.
func (n *linkedNode) home() *project {
	for n.Parent != nil {
		n = n.Parent
	}
	return n.Project
}

// below are the written nodes n takes fields and nodes from, nearest first.
func (n *linkedNode) below() []*linkedNode { return slices.Concat(n.Same, n.Source) }

// made are the written nodes n is made of, nearest first.
func (n *linkedNode) made() []*linkedNode {
	if n.Taken {
		return n.below()
	}
	return append([]*linkedNode{n}, n.below()...)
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

// mayBeUnwritten says whether a name may name no node yet. Only a mount's name does, the one field that takes a volume
// and nothing else: without a dot it is then the top-level volume `deploy add` writes (D-VOL-2, D-VAL-2).
func mayBeUnwritten(p *project, name string, kinds []string) bool {
	_, path, _ := locate(p, name)
	return slices.Equal(kinds, []string{"volume"}) && slices.Equal(path, []string{name})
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
	return fmt.Errorf("the references form a circle: %s", places(append(slices.Clone(path), path[0]), " -> "))
}

// places are the names of nodes, each with its file and line.
func places(nodes []*linkedNode, between string) string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = fmt.Sprintf("%s (%s)", n.Identity, n.at())
	}
	return strings.Join(out, between)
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
		for _, below := range n.below() {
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
