package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/sdk/buildcache"
)

func canonicalProviderRef(class ProviderClass, word, parent, callerRef string) string {
	if callerRef != "" {
		return callerRef
	}
	ref, ok := pluginProviderRef(providerKey(class, word, parent))
	if !ok || ref == "" {
		return ""
	}
	return "@" + ref
}

type hostBuilder func(ctx context.Context, specJSON []byte, build buildEngineContext) ([]byte, error)

// hostBuilders maps a HostBuild kind → its host-side builder. Populated at package-var init time
// (before any init(), like the substrate/preresolver registries), so the lookup is race-free.
var hostBuilders = map[string]hostBuilder{}

// registerHostBuilder records one host-builder kind (F10). Panics on a duplicate (a startup
// invariant, like registerCompiledPlugin).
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

// typedHostBuilder adapts a typed host-builder onto the []byte hostBuilder wire: it decodes
// specJSON into In, runs fn, and marshals Out. Domain errors stay the builder's own convention
// (an in-band Reply.Error the fn sets before returning a nil error, or a Go error the fn returns);
// a DECODE failure is a host-side contract bug and returns a Go error tagged with label. No
// per-builder json.Unmarshal/marshalJSON skeleton is hand-rolled.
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

// hostBuildPluginBinary is the "plugin-binary" host-builder (F10): build a candy's plugin provider
// binary on the host (buildcache.Build — the ONE store-backed build cache), returning {"path": …}.
// The concrete host-build proving the HostBuild capability.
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
