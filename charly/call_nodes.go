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
	with, err := withLocal(c.Context, loads)
	if err != nil {
		return nil, nil, callerror.Errorf("unmet", "%s: %q is no node of the project, and %s", row, ref, err)
	}
	for _, load := range with[len(loads):] {
		if n := load.named[ref]; n != nil {
			return load, n, nil
		}
	}
	return with[0], nil, nil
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
	var loads []*loadedProject
	if of := projectOf(ctx); !of.outside() {
		project, err := of.valid(row)
		if err != nil {
			return nil, err
		}
		loads = append(loads, project)
	}
	loads, err := withLocal(ctx, loads)
	if err != nil {
		return nil, callerror.Errorf("unmet", "%s: %s", row, err)
	}
	return loads, nil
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
