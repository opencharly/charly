package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/sdk/buildcache"
)

type hostBuilder func(ctx context.Context, specJSON []byte, build buildEngineContext) ([]byte, error)

// hostBuilders maps a kind of host work to the function that does it. It is filled before any init function runs.
var hostBuilders = map[string]hostBuilder{}

// registerHostBuilder records one host-builder kind. It panics on a duplicate, which is a mistake in this
// binary.
func registerHostBuilder(kind string, fn hostBuilder) {
	if kind == "" || fn == nil {
		panic("registerHostBuilder: empty kind or nil builder")
	}
	if _, dup := hostBuilders[kind]; dup {
		panic(fmt.Sprintf("registerHostBuilder: duplicate host-builder for %q", kind))
	}
	hostBuilders[kind] = fn
}

// hostBuilderFor returns the registered host-builder for kind, if any.
func hostBuilderFor(kind string) (hostBuilder, bool) {
	fn, ok := hostBuilders[kind]
	return fn, ok
}

// typedHostBuilder adapts a typed function to hostBuilder: it decodes the input and encodes the result.
func typedHostBuilder[In, Out any](label string, fn func(context.Context, In, buildEngineContext) (Out, error)) hostBuilder {
	return func(ctx context.Context, specJSON []byte, build buildEngineContext) ([]byte, error) {
		var in In
		if err := json.Unmarshal(specJSON, &in); err != nil {
			return nil, fmt.Errorf("%s host-build: decode request: %w", label, err)
		}
		out, err := fn(ctx, in, build)
		if err != nil {
			return nil, err
		}
		return marshalJSON(out)
	}
}

// pluginBinarySpec is the "plugin-binary" host-build request: the candy dir + provider name to
// `go build` on the host toolchain.
type pluginBinarySpec struct {
	CandyDir string `json:"candy_dir"`
	Name     string `json:"name"`
}

// hostBuildPluginBinary builds a plugin's program and returns its path.
func hostBuildPluginBinary(ctx context.Context, spec pluginBinarySpec, _ buildEngineContext) (map[string]string, error) {
	if spec.CandyDir == "" || spec.Name == "" {
		return nil, fmt.Errorf("plugin-binary host-build: spec requires candy_dir + name")
	}
	res, err := buildcache.Build(ctx, buildcache.Request{SrcDir: spec.CandyDir, Name: spec.Name})
	if err != nil {
		return nil, err
	}
	return map[string]string{"path": res.ViewPath}, nil
}

// Register the plugin-binary host-builder at package-var init (before any init()), like the
// substrate/preresolver registries.
var _ = func() bool {
	registerHostBuilder("plugin-binary", typedHostBuilder("plugin-binary", hostBuildPluginBinary))
	return true
}()
