package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/opencharly/charly/charly/internal/ir"
	"github.com/opencharly/charly/charly/internal/registry"
	"github.com/opencharly/sdk/download"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// refersTo is the node that a field of a node names, or nil. The nearest of the written nodes it is made of says it.
func (l *projectLink) refersTo(n *linkedNode, name string) *linkedNode {
	for _, m := range n.made() {
		if ref := field(m.Body, name); ref != nil {
			return l.targets[ref]
		}
	}
	return nil
}

// systemOf is the `os` of the source a box is made from in the end (D-SRC-2). The load refuses a box whose source names
// none (D-VAL-19).
func (p *loadedProject) systemOf(box *linkedNode) *linkedNode {
	source := box
	for source.kind() == "box" {
		source = p.refersTo(source, "from")
	}
	return p.refersTo(source, "os")
}

// osBody is the body of an `os` node.
func osBody(n *linkedNode) (spec.Os, error) {
	var out spec.Os
	body, err := n.body()
	if err != nil {
		return out, err
	}
	data, err := json.Marshal(body.Value)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(data, &out)
}

// overridesOf are the keys of `os_override:` that match an `os`, the most specific first: its name, its family and the
// words it inherits, each followed by those the `os` of that name adds (D-SRC-2).
func (p *loadedProject) overridesOf(os *linkedNode) ([]spec.Name, error) {
	var keys []spec.Name
	var add func(n *linkedNode) error
	add = func(n *linkedNode) error {
		keys = append(keys, spec.Name(n.Name))
		body, err := osBody(n)
		if err != nil {
			return err
		}
		for _, word := range append([]spec.Name{body.Family}, body.Inherit...) {
			if slices.Contains(keys, word) {
				continue
			}
			named := p.osNamed(n, word)
			if named == nil {
				keys = append(keys, word)
				continue
			}
			if err := add(named); err != nil {
				return err
			}
		}
		return nil
	}
	return keys, add(os)
}

// osNamed is the `os` node of a name: that of the project of n before one of another project.
func (p *loadedProject) osNamed(n *linkedNode, name spec.Name) *linkedNode {
	if own := p.Nodes[n.Project][string(name)]; own != nil && own.kind() == "os" {
		return own
	}
	for _, other := range p.Order {
		if other.Identity == string(name) && other.kind() == "os" {
			return other
		}
	}
	return nil
}

// buildArch is what `uname -m` prints on a processor (D-SCH-7).
var buildArch = map[string]string{"amd64": "x86_64", "arm64": "aarch64", "arm": "armv7l"}

// irOf is the IR of a box: what its stack installs on its start artifact, which stands in the directory start.
func (p *loadedProject) irOf(ctx context.Context, box *linkedNode, store *storekit.Store, start string) ([]spec.Action, error) {
	system := p.systemOf(box)
	body, err := osBody(system)
	if err != nil {
		return nil, err
	}
	s := ir.Stack{
		Resolve: func(address string) (string, error) {
			digest, err := download.Get(ctx, store, download.Request{URL: address, Refresh: refreshTags})
			return strings.TrimPrefix(digest, "sha256:"), err
		},
	}
	if s.Override, err = p.overridesOf(system); err != nil {
		return nil, err
	}
	for _, name := range body.Inherit_package {
		s.Package = append(s.Package, name)
	}
	if base := p.refersTo(box, "from"); base.kind() == "box" {
		s.Has = len(p.stacks[base])
	}
	put := heldContent{store}.PutBlob
	in := map[spec.Ref]bool{}
	for _, one := range p.stacks[box] {
		body, err := one.body()
		if err != nil {
			return nil, err
		}
		in[p.refs[one.linkedNode]] = true
		s.Candy = append(s.Candy, ir.Candy{Identity: p.refs[one.linkedNode], Body: body.Value, Copy: func(name string) (spec.Digest, error) {
			return one.copied(name, put)
		}})
	}
	if s.Skill, err = p.skillsOf(in, put); err != nil {
		return nil, err
	}
	s.Name = p.nameOf(string(body.Base_user), s.Candy, start)
	return ir.Compile(s)
}

// copied puts a file of the node's repository into the store and answers its digest (D-IR-9).
func (n *linkedNode) copied(name string, put func([]byte) (string, error)) (spec.Digest, error) {
	root, err := os.OpenRoot(n.Project.Dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(name)
	if err != nil {
		return "", callerror.Errorf("invalid", "%s", err)
	}
	digest, err := put(data)
	return spec.Digest(digest), err
}

// skillsOf are the skills and the agent definitions of the candies in a stack, by the names their harness knows them by
// (the heading *Kinds and directives*). The directory of a skill, and the file of an agent definition, has that name (D-VAL-27).
func (p *loadedProject) skillsOf(in map[spec.Ref]bool, put func([]byte) (string, error)) ([]ir.Skill, error) {
	var skills []ir.Skill
	for _, name := range slices.Sorted(maps.Keys(p.named)) {
		n := p.named[name]
		if n.kind() != "skill" {
			continue
		}
		owner := p.refersTo(n, "owner")
		if owner == nil || !in[p.refs[owner]] {
			continue
		}
		files, err := n.files(put)
		if err != nil {
			return nil, callerror.Errorf("invalid", "%s: %s: %s", n.at(), name, err)
		}
		location := path.Clean(field(n.Resolved, "location").Value)
		skill := ir.Skill{Owner: p.refs[owner], Agent: field(n.Resolved, "agent") != nil, File: map[string]spec.Digest{}}
		if skill.Agent {
			skill.File[path.Base(location)] = files[location]
		} else {
			dir := path.Dir(location)
			for file, digest := range files {
				skill.File[path.Join(path.Base(dir), strings.TrimPrefix(file, dir+"/"))] = digest
			}
		}
		skills = append(skills, skill)
	}
	return skills, nil
}

// nameOf is the value of a name charly supplies (D-SCH-7): of the box's user as the start artifact has the account, or
// as the stack makes it, and of the processor charly runs on.
func (p *loadedProject) nameOf(user string, stack []ir.Candy, start string) func(string) (string, error) {
	account := sync.OnceValues(func() (registry.Account, error) {
		account, there, err := registry.AccountOf(start, user)
		if err != nil || there {
			return account, err
		}
		for _, one := range stack {
			users, _ := one.Body["user"].(map[string]any)
			if made, ok := users[user]; ok {
				account = registry.Account{Home: "/home/" + user}
				if of, _ := made.(map[string]any); of["uid"] != nil {
					account.UID = fmt.Sprint(of["uid"])
				}
				return account, nil
			}
		}
		return account, callerror.Errorf("invalid", "the start image has no account %s, and no candy of the stack makes one", user)
	})
	return func(name string) (string, error) {
		switch name {
		case "ARCH":
			return runtime.GOARCH, nil
		case "BUILD_ARCH":
			return buildArch[runtime.GOARCH], nil
		}
		if user == "" {
			return "", callerror.Errorf("invalid", "the `os` of the box names no `base_user`")
		}
		if name == "USER" {
			return user, nil
		}
		of, err := account()
		if err != nil {
			return "", err
		}
		value := map[string]string{"HOME": of.Home, "UID": of.UID, "GID": of.GID}[name]
		if value == "" {
			return "", callerror.Errorf("invalid", "the account %s has none until the build makes it; its `user:` can say its `uid`", user)
		}
		return value, nil
	}
}
