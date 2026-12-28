package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// stackedNode is a box or a candy of a stack, and how the box reaches it.
type stackedNode struct {
	*linkedNode
	Way string

	installed bool // false while what it requires is still being read
}

// revless names a node whatever rev of its repository it is read at.
func (n *linkedNode) revless() string {
	repo := n.Project.Key
	if !filepath.IsAbs(repo) {
		repo, _, _ = strings.Cut(repo, "@")
	}
	return repo + ":" + n.Identity
}

// stack composes what every box and deployment of the load is built from.
func (l *projectLink) stack() error {
	var errs []error
	for _, n := range l.Order {
		if n.deployment() || n.kind() == "box" {
			if _, err := l.stackOf(n); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// stackOf is what a node is built from, in the order it is installed: of a box its `from:` chain, the candies it
// requires, those written inside it, and itself; of a deployment the stack of the box it starts from, and the
// candies it requires and holds itself, as a `local` does. Each candy comes after those it requires (D-CANDY-2).
func (l *projectLink) stackOf(n *linkedNode) ([]*stackedNode, error) {
	if stack, ok := l.stacks[n]; ok {
		return stack, nil
	}
	var base *linkedNode
	for _, m := range n.made() {
		// What a deployment takes from another one is in what it is made of.
		if from := field(m.Body, "from"); from != nil && l.targets[from] != nil && !l.targets[from].deployment() {
			base = l.targets[from]
			break
		}
	}
	l.stacks[n] = nil // what stays of it when it fails, so that no other node repeats the error
	var stack []*stackedNode
	if base != nil {
		below, err := l.stackOf(base)
		if err != nil {
			return nil, err
		}
		for _, s := range below {
			stack = append(stack, &stackedNode{linkedNode: s.linkedNode, Way: n.Identity + " -> " + s.Way, installed: true})
		}
	}
	if n.deployment() || n.kind() == "box" {
		var err error
		if stack, err = l.install(n, stack); err != nil {
			return nil, err
		}
	}
	if n.deployment() {
		stack = stack[:len(stack)-1] // it runs what is installed
	}
	l.stacks[n] = stack
	return stack, nil
}

// install puts the candies of a box, and the box, on the stack it is from, and those of a deployment too. A candy
// reached at several revs enters once, at the rev the box's own `require:` names (D-CANDY-2).
func (l *projectLink) install(box *linkedNode, stack []*stackedNode) ([]*stackedNode, error) {
	reached, chosen := map[string]*stackedNode{}, map[string]*linkedNode{}
	for _, s := range stack {
		reached[s.revless()] = s
	}
	for _, candy := range l.requires(box) {
		if other := chosen[candy.revless()]; other != nil && other != candy {
			return nil, severalRevs(box, box.Identity+" -> "+other.where(), box.Identity+" -> "+candy.where())
		}
		chosen[candy.revless()] = candy
	}
	var visit func(n *linkedNode, way string) error
	visit = func(n *linkedNode, way string) error {
		if own := chosen[n.revless()]; own != nil {
			n = own
		}
		if n != box {
			way += " -> " + n.where()
		}
		if s := reached[n.revless()]; s != nil {
			switch {
			case s.linkedNode != n:
				return severalRevs(box, s.Way, way)
			case !s.installed:
				return fmt.Errorf("%s: %s: the candies of its stack require each other in a circle: %s", box.at(), box.Identity, way)
			}
			return nil
		}
		s := &stackedNode{linkedNode: n, Way: way}
		reached[n.revless()] = s
		for _, candy := range l.requires(n) {
			if err := visit(candy, way); err != nil {
				return err
			}
		}
		for _, inner := range n.holds() {
			if err := visit(inner, way); err != nil {
				return err
			}
		}
		s.installed = true
		stack = append(stack, s)
		return nil
	}
	return stack, visit(box, box.Identity)
}

// requires are the candies a node names in its `require:`, or takes with that field from its source.
func (l *projectLink) requires(n *linkedNode) []*linkedNode {
	var out []*linkedNode
	for _, m := range n.made() {
		if require := field(m.Body, "require"); require != nil {
			for candy := range scalars(require) {
				out = append(out, l.targets[candy])
			}
			break
		}
	}
	return out
}

// holds are the candies that stand inside a node, as they are written.
func (n *linkedNode) holds() []*linkedNode {
	var out []*linkedNode
	for _, m := range n.made() {
		for _, inner := range m.Inner {
			if candy := n.Placed[inner.Name]; candy.Kind == defaultKind && !slices.Contains(out, candy) {
				out = append(out, candy)
			}
		}
	}
	return out
}

// where is a node with the project it is read from.
func (n *linkedNode) where() string { return n.Identity + " (" + n.Project.Key + ")" }

func severalRevs(box *linkedNode, one, other string) error {
	return fmt.Errorf("%s: %s reaches one candy at two revs: %s, and %s; name the rev to use in the `require:` of %s, or build on a box that carries that rev (D-CANDY-2)", box.at(), box.Identity, one, other, box.Identity)
}
