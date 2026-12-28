package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// hostNodeRow answers `get node`: every node of the asked kinds in the whole load, with the digests of the files it
// names, whose contents it puts in the store (D-PROTO-21).
func hostNodeRow(ctx context.Context, key spec.NodeKey, headerJSON []byte) (spec.NodeSet, error) {
	call, err := servedCall(ctx, "get node", headerJSON)
	if err != nil {
		return nil, err
	}
	project := projectOf(call.Context)
	if project.outside() {
		return nil, invalidLoad(fmt.Errorf("outside a project: %w", noProjectError{project.dir}))
	}
	done := project.outcome.Load()
	if done == nil {
		return nil, callerror.Errorf("unmet", "node: the project is not validated yet")
	}
	if done.err != nil {
		return nil, invalidLoad(done.err)
	}
	content, err := storekit.Open()
	if err != nil {
		return nil, callerror.Errorf("unavailable", "node: %s", err)
	}
	nodes, err := done.project.nodesOf(key.Kind, heldContent{content}.PutBlob)
	if err != nil {
		return nil, invalidLoad(err)
	}
	return nodes, nil
}

// invalidLoad is the error `invalid` with a diagnostic for each of the errors err joins.
func invalidLoad(err error) error {
	out := &callerror.Error{Said: spec.Error{Code: "invalid", Message: "node: the load has errors"}}
	var add func(err error)
	add = func(err error) {
		if all, ok := err.(interface{ Unwrap() []error }); ok {
			for _, one := range all.Unwrap() {
				add(one)
			}
			return
		}
		out.Said.Diagnostic = append(out.Said.Diagnostic, spec.Diagnostic{Severity: "error", Message: err.Error()})
	}
	add(err)
	return out
}

// nodesOf are the nodes of these kinds by their name in the load, put keeping the content of a file and answering its
// digest. A kind that no project of the load has is an error (D-PROTO-21).
func (p *loadedProject) nodesOf(kinds []spec.Word, put func([]byte) (string, error)) (spec.NodeSet, error) {
	known := map[spec.Word]bool{}
	for _, s := range p.Scopes {
		for word := range s.Project.kinds.Kinds {
			known[bareWord(word)] = true
		}
	}
	var errs []error
	for _, kind := range kinds {
		if !known[kind] {
			errs = append(errs, fmt.Errorf("%s is a kind in no project of the load", kind))
		}
	}
	nodes := spec.NodeSet{}
	for _, name := range slices.Sorted(maps.Keys(p.named)) {
		n := p.named[name]
		if !slices.Contains(kinds, n.word()) {
			continue
		}
		body, err := n.body()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		files, err := n.files(put)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", n.at(), name, err))
			continue
		}
		repo, rev := n.Project.origin()
		if repo == "" {
			errs = append(errs, fmt.Errorf("%s: %s: its project states no `repo:`", n.at(), name))
		}
		seen := p.kindNode(n, body.Value)
		nodes[string(name)] = spec.LoadNode{
			Identity: seen.Identity, Kind: seen.Kind, Body: seen.Body, Reference: seen.Reference,
			Image_registry: seen.Image_registry, File: files, Repo: repo, Rev: rev,
		}
	}
	return nodes, errors.Join(errs...)
}

// origin is the repository of a project, and the rev it was read at if it was not read from a directory.
func (p *project) origin() (spec.Repo, spec.Rev) {
	if filepath.IsAbs(p.Key) {
		return spec.Repo(p.Head.Repo), ""
	}
	repo, rev, _ := strings.Cut(p.Key, "@")
	if rev == overrideKey {
		rev = ""
	}
	return reportedRepo(repo), spec.Rev(rev)
}

// files are the files of its repository a node names, each with those below a `references/` directory next to it, by
// the digest of their content. No symbolic link leads out of the repository.
func (n *linkedNode) files(put func([]byte) (string, error)) (map[string]spec.Digest, error) {
	root, err := os.OpenRoot(n.Project.Dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	files := map[string]spec.Digest{}
	var errs []error
	add := func(name string) {
		if _, ok := files[name]; ok {
			return
		}
		data, err := root.ReadFile(name)
		if err != nil {
			errs = append(errs, err)
			return
		}
		digest, err := put(data)
		errs, files[name] = append(errs, err), spec.Digest(digest)
	}
	schemaWalk{table: n.Project.kinds, relPath: func(at *yaml.Node) {
		name := path.Clean(at.Value)
		add(name)
		beside := path.Join(path.Dir(name), "references")
		if info, err := root.Stat(beside); errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
			return
		}
		errs = append(errs, fs.WalkDir(root.FS(), beside, func(name string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				add(name)
			}
			return err
		}))
	}}.mapping(n.Resolved, n.forms)
	return files, errors.Join(errs...)
}
