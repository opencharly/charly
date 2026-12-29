package main

import (
	"fmt"
	"slices"

	"go.yaml.in/yaml/v4"
)

// implicitVolumes makes the implicit inner volume of each mount that names none (D-VOL-2): a node of the kind
// volume at <deployment>.<mount>, with the mount's `type` and `host`, which the kind judges like a written one.
func (l *projectLink) implicitVolumes() error {
	for _, n := range l.all {
		if !n.deployment() {
			continue
		}
		mounts := field(n.Resolved, "mount")
		if mounts == nil || mounts.Kind != yaml.MappingNode {
			continue
		}
		for key, mount := range entries(mounts) {
			if field(mount, "name") != nil {
				continue
			}
			identity := n.Identity + "." + key.Value
			if _, written := n.Placed[key.Value]; written {
				return fmt.Errorf("%s:%d: %s: the mount %s and a node written in it have one name (D-NEST-4)", n.File, n.Line, n.Identity, key.Value)
			}
			body := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: mount.Line, Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "description", Line: mount.Line},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "The volume of the mount " + key.Value + " of " + n.Identity + ".", Line: mount.Line}, // D-KIND-3
			}}
			for k, v := range entries(mount) {
				if k.Value == "type" || k.Value == "host" {
					body.Content = append(body.Content, k, v)
				}
			}
			forms, at, err := n.Project.kinds.Kinds["volume"].formsWith(body)
			if err != nil {
				return fmt.Errorf("%s:%d: %s: %w", n.File, at.Line, identity, err)
			}
			// A declared mount point, which names no path of its own, starts as the box's content there (D-VOL-7).
			var refs []nodeReference
			if box := l.boxOf(n); box != nil && field(mount, "path") == nil {
				body.Content = append(body.Content,
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "from", Line: mount.Line},
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: box.Name, Line: mount.Line})
				refs = []nodeReference{*box}
			}
			volume := &linkedNode{
				documentNode: &documentNode{Name: key.Value, Kind: "volume", File: n.File, Line: n.Line, Key: key, Body: body, forms: forms},
				Identity:     identity, Project: n.Project, Parent: n, Placed: map[string]*linkedNode{}, Refs: refs,
			}
			volume.Resolved = l.withDefaults(volume)
			l.implicit = append(l.implicit, volume)
			// Its words count like written ones for what the project uses (D-PLUG-6, D-LOAD-4).
			n.Project.Words = append(n.Project.Words, documentWords{Document: n.File, Words: n.Project.kinds.nodeWords(volume.documentNode)})
		}
	}
	l.all = append(l.all, l.implicit...)
	return nil
}

// boxOf is the reference to the box the deployment n is made from, through the deployments it is an instance of
// (D-DEP-9); nil when it is made from no box, such as from a source.
func (l *projectLink) boxOf(n *linkedNode) *nodeReference {
	if ref := l.runs(n); ref != nil && ref.To.kind() == "box" {
		return ref
	}
	return nil
}

// runs is the reference to the box or the source whose artifact the deployment n runs: its own `from:`, or that of
// the deployment it is an instance of (D-DEP-9). It is nil when n runs none.
func (l *projectLink) runs(n *linkedNode) *nodeReference {
	for seen := map[*linkedNode]bool{}; !seen[n]; {
		seen[n] = true
		from := field(n.Resolved, "from")
		if from == nil {
			return nil
		}
		at := slices.IndexFunc(n.Refs, func(r nodeReference) bool { return r.Name == from.Value })
		if at < 0 {
			return nil
		}
		if !n.Refs[at].To.deployment() {
			return &n.Refs[at]
		}
		if n = n.Refs[at].To; n.word() == "volume" { // a clone starts as that volume's content, not as its image (D-VOL-7)
			return nil
		}
	}
	return nil
}
