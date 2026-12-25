package main

import (
	"context"
	"errors"
	"os"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// node finds a node of call c by its name, with the load it is in. The nodes of a call are those of its project, then
// those of the local document as it stands (D-ROLE-7); outside a project there are only the latter (D-PLUG-5). A name
// that none of them has gives no node.
func (c hostCoreCall) node(row string, ref spec.Ref) (*loadedProject, *linkedNode, error) {
	if whileValidating(c.Context) {
		return nil, nil, callerror.Errorf("unmet", "%s: no node has a value while nodes are validated (D-ROLE-8)", row)
	}
	var project *loadedProject
	if !outsideProject() {
		var err error
		if project, err = projectOfCall(row); err != nil {
			return nil, nil, err
		}
		if n := project.named[ref]; n != nil {
			return project, n, nil
		}
	}
	local, err := standingDocument(c.Context)
	if err != nil {
		return nil, nil, callerror.Errorf("unmet", "%s: %q is no node of the project, and the local document does not load:\n%s", row, ref, err)
	}
	if n := local.named[ref]; n != nil || project == nil {
		return local, n, nil
	}
	return project, nil, nil
}

// localContent is a local document with one content.
type localContent struct{ file, digest string }

// localLoads are the local documents this process loaded, each content once.
var localLoads sharedWork[localContent, *loadedProject]

// standingDocument is the local document as it stands, loaded. A host without one has an empty one.
func standingDocument(ctx context.Context) (*loadedProject, error) {
	file, err := localDocument()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return localLoads.get(ctx, localContent{file, contentDigest(data)}, func(ctx context.Context) (*loadedProject, error) {
		return loadLocalDocument(ctx, file, data)
	})
}

// validatingKey marks the context in which nodes are validated, and that of each call made for it.
type validatingKey struct{}

// whileValidating says whether ctx belongs to the validation of a load.
func whileValidating(ctx context.Context) bool { return ctx.Value(validatingKey{}) != nil }
