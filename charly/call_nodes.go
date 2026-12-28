package main

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// node finds a node of call c by its name, with the load it is in. The nodes of a call are those of its project, then
// those of the local document as it stands (D-ROLE-7); outside a project there are only the latter (D-PLUG-5). A name
// that none of them has gives no node. A call made for the validation of a load finds the nodes of that load too.
func (c hostCoreCall) node(row string, ref spec.Ref) (*loadedProject, *linkedNode, error) {
	loads := loadsInValidation(c.Context)
	if of := projectOf(c.Context); !of.outside() && (len(loads) == 0 || of.outcome.Load() != nil) {
		project, err := of.valid(row)
		if err != nil {
			return nil, nil, err
		}
		loads = append([]*loadedProject{project}, loads...)
	}
	for _, load := range loads {
		if n := load.named[ref]; n != nil {
			return load, n, nil
		}
	}
	file, err := localDocument()
	if err != nil {
		return nil, nil, err
	}
	if !slices.ContainsFunc(loads, func(load *loadedProject) bool { return load.Scopes[0].Project.Key == file }) {
		local, err := standingDocument(c.Context, file)
		if err != nil {
			return nil, nil, callerror.Errorf("unmet", "%s: %q is no node of the project, and the local document does not load:\n%s", row, ref, err)
		}
		if n := local.named[ref]; n != nil {
			return local, n, nil
		}
		loads = append(loads, local)
	}
	return loads[0], nil, nil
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
