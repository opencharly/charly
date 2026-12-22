package main

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// builtinPlugin holds code and files from one exact pin. Generated code
// supplies the provenance fields and the server in a single registration.
type builtinPlugin struct {
	Repo string
	Rev  spec.Rev
	Tag  spec.RepositoryTag
	Tree fs.FS

	server pb.CharlyServer
	words  []spec.Key
}

var builtinPlugins []builtinPlugin

func registerCompiledPlugin(entry builtinPlugin, server pb.CharlyServer, _ func([]string) int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	builtinPlugins, err = registerBuiltin(ctx, builtinPlugins, entry, server)
	if err != nil {
		panic(err)
	}
}

func registerBuiltin(ctx context.Context, existing []builtinPlugin, entry builtinPlugin, server pb.CharlyServer) ([]builtinPlugin, error) {
	if entry.Repo == "" || entry.Rev == "" || entry.Tag == "" || entry.Tree == nil || server == nil {
		return existing, fmt.Errorf("incomplete generated built-in %s@%s", entry.Repo, entry.Rev)
	}
	for _, p := range existing {
		if p.Repo == entry.Repo && (p.Rev == entry.Rev || p.Tag == entry.Tag) {
			return existing, fmt.Errorf("duplicate built-in %s@%s", entry.Repo, entry.Rev)
		}
	}
	reply, err := server.Describe(ctx, &pb.Empty{})
	if err != nil {
		return existing, fmt.Errorf("built-in %s@%s describe: %w", entry.Repo, entry.Rev, err)
	}
	desc, err := decodeDescription(reply)
	if err != nil {
		return existing, fmt.Errorf("built-in %s@%s describe: %w", entry.Repo, entry.Rev, err)
	}
	module := string(desc.Module)
	if module != entry.Repo && !strings.HasPrefix(module, entry.Repo+"/") {
		return existing, fmt.Errorf("built-in %s@%s describe.module: %q is outside the registered repository", entry.Repo, entry.Rev, desc.Module)
	}
	entry.server = server
	entry.words = describedKeys(desc)
	return append(existing, entry), nil
}

func builtinKeys(entry builtinPlugin) ([]spec.Key, error) {
	for _, p := range builtinPlugins {
		if p.Repo == entry.Repo && p.Rev == entry.Rev && p.Tag == entry.Tag && p.server != nil {
			return slices.Clone(p.words), nil
		}
	}
	return nil, fmt.Errorf("no registered built-in %s@%s (%s)", entry.Repo, entry.Rev, entry.Tag)
}
