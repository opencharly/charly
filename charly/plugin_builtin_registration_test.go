package main

import (
	"context"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

type registeredTestServer struct {
	pb.UnimplementedCharlyServer
	desc  spec.DescribeOutput
	calls int
}

func (s *registeredTestServer) Describe(ctx context.Context, req *pb.Empty) (*pb.DescribeOutput, error) {
	s.calls++
	return sdk.NewMeta(s.desc).Describe(ctx, req)
}

func TestGeneratedBuiltinRegistration(t *testing.T) {
	saved := builtinPlugins
	builtinPlugins = nil
	t.Cleanup(func() { builtinPlugins = saved })
	entry := builtinPlugin{Repo: "github.com/opencharly/plugin-box", Rev: "exact-rev", Tag: "v2026.355.2117", Tree: fstest.MapFS{}}
	server := &registeredTestServer{}
	server.desc.Module = spec.Module(entry.Repo + "/candy/plugin-box")
	server.desc.Method.Subcommand = map[string][]spec.Word{"box": {"run"}}
	registerCompiledPlugin(entry, server)
	if len(builtinPlugins) != 1 || server.calls != 1 || !slices.Equal(builtinPlugins[0].words, []spec.Key{"subcommand:box"}) {
		t.Fatalf("registered %+v after %d calls of Describe", builtinPlugins, server.calls)
	}
	if _, err := registerBuiltin(t.Context(), builtinPlugins, entry, server); err == nil || server.calls != 1 {
		t.Fatal("duplicate was not refused before Describe")
	}
	// Those of a release candidate are built from commits, which have no tag to tell apart.
	first, second := entry, entry
	first.Tag, second.Rev, second.Tag = "", "other-rev", ""
	both, err := registerBuiltin(t.Context(), nil, first, server)
	if err == nil {
		both, err = registerBuiltin(t.Context(), both, second, server)
	}
	if err != nil || len(both) != 2 {
		t.Fatalf("two commits of a plugin: %d, %v", len(both), err)
	}
	server.desc.Module = spec.Module(entry.Repo + "-similar")
	if got, err := registerBuiltin(t.Context(), nil, entry, server); err == nil || len(got) != 0 {
		t.Fatal("an adjacent repository was admitted")
	}
}
