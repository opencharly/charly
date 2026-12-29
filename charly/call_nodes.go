package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// node finds a node of call c by its name, with the load it is in. The nodes of a call are those of its project, then
// those of the local document as it stands (D-ROLE-9); outside a project there are only the latter (D-PLUG-5). A name
// that none of them has gives no node. A call made for the validation of a load finds the nodes of that load too.
func (c hostCoreCall) node(row string, ref spec.Ref) (*loadedProject, *linkedNode, error) {
	loads, err := besideProject(c.Context, row, loadsInValidation(c.Context))
	if err != nil {
		return nil, nil, err
	}
	for _, load := range loads {
		if n := load.named[ref]; n != nil {
			return load, n, nil
		}
	}
	with, err := withLocal(c.Context, loads)
	if err != nil {
		return nil, nil, noLocalDocument(c.Context, row, fmt.Sprintf("%q is no node of the project, and %s", ref, err))
	}
	for _, load := range with[len(loads):] {
		if n := load.named[ref]; n != nil {
			return load, n, nil
		}
	}
	return with[0], nil, nil
}

// besideProject are the project of the call and the loads after it. Outside a project, and while the loads of a project
// that is not loaded yet are validated, they are the loads alone.
func besideProject(ctx context.Context, row string, loads []*loadedProject) ([]*loadedProject, error) {
	of := projectOf(ctx)
	if of.outside() || len(loads) > 0 && of.outcome.Load() == nil {
		return loads, nil
	}
	project, err := of.valid(row)
	if err != nil {
		return nil, err
	}
	return append([]*loadedProject{project}, loads...), nil
}

// noLocalDocument is the error of a row that cannot read the local document. A call that is over says that, because
// the document may be right (D-PROTO-8).
func noLocalDocument(ctx context.Context, row, why string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", row, context.Cause(ctx))
	}
	return callerror.Errorf("unmet", "%s: %s", row, why)
}

// withLocal are the loads and the local document as it stands, once.
func withLocal(ctx context.Context, loads []*loadedProject) ([]*loadedProject, error) {
	file, err := localDocument()
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(loads, func(load *loadedProject) bool { return load.Scopes[0].Project.Key == file }) {
		return loads, nil
	}
	local, err := standingDocument(ctx, file)
	if err != nil {
		return nil, fmt.Errorf("the local document does not load:\n%w", err)
	}
	return append(slices.Clone(loads), local), nil
}

// loadsOf are the loads whose nodes a call finds outside a validation: that of its project, and the local document.
func loadsOf(ctx context.Context, row string) ([]*loadedProject, error) {
	loads, err := besideProject(ctx, row, nil)
	if err != nil {
		return nil, err
	}
	if loads, err = withLocal(ctx, loads); err != nil {
		return nil, noLocalDocument(ctx, row, err.Error())
	}
	return loads, nil
}

// nodeInput is what core derives of the node n of load for a plugin (D-ROLE-10). The volume that a mount names may stand
// in the local document, which the load does not know (D-VOL-2): it is a reference of n too, once it is written.
func (c hostCoreCall) nodeInput(ctx context.Context, load *loadedProject, n *linkedNode) (spec.NodeInput, error) {
	in, err := load.nodeInput(ctx, n)
	if err != nil {
		return in, err
	}
	mounts, _ := in.Body["mount"].(map[string]any)
	for _, mount := range mounts {
		written, _ := mount.(map[string]any)
		name, named := written["name"].(string)
		if _, known := in.Reference[name]; known || !named {
			continue
		}
		of, volume, err := c.node("mount", spec.Ref(name))
		if err != nil {
			return in, err
		}
		if volume == nil || volume.kind() != "volume" { // volumeNode refuses it where the volume is needed
			continue
		}
		if in.Reference[name], err = of.resolveNode(ctx, volume); err != nil {
			return in, err
		}
	}
	return in, nil
}

// standingDocument is the local document in file as it stands, loaded. A host without one has an empty one.
func standingDocument(ctx context.Context, file string) (*loadedProject, error) {
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	loaded, err := linkLocalDocument(ctx, file, data)
	if err != nil {
		return nil, err
	}
	return projectOf(ctx).work.locals.get(ctx, loaded.Digest, func(ctx context.Context) (*loadedProject, error) {
		return loaded, loaded.validateKept(ctx)
	})
}

// validatingKey marks the context in which nodes are validated, and that of each call made for it.
type validatingKey struct{}

// loadsInValidation are the loads whose validation ctx belongs to, the first one begun first.
func loadsInValidation(ctx context.Context) []*loadedProject {
	loads, _ := ctx.Value(validatingKey{}).([]*loadedProject)
	return loads
}
