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

// localLoads are the local documents this process loaded, each under the digest of all that its load is made of
// (D-LOAD-4).
var localLoads sharedWork[spec.Digest, *loadedProject]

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
	return localLoads.get(ctx, loaded.Digest, func(ctx context.Context) (*loadedProject, error) {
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
