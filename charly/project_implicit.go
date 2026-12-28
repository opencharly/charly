package main

import (
	"fmt"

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
			volume := &linkedNode{
				documentNode: &documentNode{Name: key.Value, Kind: "volume", File: n.File, Line: n.Line, Key: key, Body: body, forms: forms},
				Identity:     identity, Project: n.Project, Parent: n, Placed: map[string]*linkedNode{},
			}
			volume.Resolved = l.withDefaults(volume)
			l.implicit = append(l.implicit, volume)
		}
	}
	l.all = append(l.all, l.implicit...)
	return nil
}
