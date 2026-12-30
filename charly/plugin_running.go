package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/opencharly/sdk/buildcache"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// localDocument is the document of this host.
func localDocument() (string, error) {
	config, err := storeroot.Dir(storeroot.RootConfig)
	return filepath.Join(config, spec.UnifiedFileName), err
}

// builtinsAlone registers the built-in plugins without a project. An override of the repository of one still
// serves its words (D-REF-9).
func builtinsAlone(builtin []builtinPlugin) (*projectRegistry, error) {
	return registerProjects(&project{}, builtin, gitRepoSource(context.Background()))
}

// askKind calls the method of a kind on the plugin that serves it. A kind without rules of its own leaves
// `validate` out of its description, and one that never had another form `migrate`. Core does not call these (D-ROLE-1):
// the kind has nothing to say, and out stays as it is.
func askKind(ctx context.Context, p servingPlugin, method, kind string, identity spec.Ref, in, out any) error {
	prov, err := providerIn(ctx, p, ClassKind, kind)
	if err != nil {
		return err
	}
	if (method == opValidate || method == opMigrate) && !prov.serves(method) {
		return nil
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	reply, err := callProvider(ctx, prov, method, identity, payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(reply, out)
}

// runningPlugins holds one running instance of each `(repo, rev)` (D-PLUG-8), for every command.
type runningPlugins struct {
	instances sharedWork[string, *pluginInstance]
}

var plugins = newRunningPlugins()

func newRunningPlugins() *runningPlugins {
	return &runningPlugins{instances: sharedWork[string, *pluginInstance]{forgetful: true}}
}

// run is the plugin p, started on the first call to it. Other calls to it wait.
func (r *runningPlugins) run(ctx context.Context, p servingPlugin) (*pluginInstance, error) {
	instance, err := projectOf(ctx).work.starts.get(ctx, p.Key, func(ctx context.Context) (*pluginInstance, error) {
		return r.instances.get(ctx, p.Key, func(ctx context.Context) (*pluginInstance, error) { return startPlugin(ctx, p) })
	})
	if errors.Is(err, errClosed) || err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("plugin %s: %w", p.Key, err)
	}
	return instance, err
}

// Close ends the start of every plugin that is not ready, and stops every plugin process, all at once. No plugin
// starts after it.
func (r *runningPlugins) Close() {
	var stopping sync.WaitGroup
	for _, p := range r.instances.close() {
		if p.stop != nil {
			stopping.Go(p.stop)
		}
	}
	stopping.Wait()
}

// startPlugin starts the plugin p, or takes the copy the binary carries.
func startPlugin(ctx context.Context, p servingPlugin) (*pluginInstance, error) {
	instance, err := startInstance(ctx, p)
	if err != nil {
		return nil, err
	}
	instance.api = func(project *callProject) *apiMessages { return project.messagesOf(p) }
	return instance, nil
}

func startInstance(ctx context.Context, p servingPlugin) (*pluginInstance, error) {
	recordHostCaller(p)
	if p.Dir == "" {
		for _, b := range builtinPlugins {
			if pluginKey(b.Repo, string(b.Rev)) == p.Key {
				return startBuiltin(ctx, p, b.server)
			}
		}
		return nil, fmt.Errorf("plugin %s: the binary carries no such plugin", p.Key)
	}
	bin, err := pluginBinary(ctx, p)
	if err != nil {
		return nil, err
	}
	instance, err := startProcess(ctx, p, []string{bin, "serve"}, pluginReadyTimeout)
	if err != nil {
		return nil, fmt.Errorf("plugin %s, of %s: %w", p.Key, p.Dir, err)
	}
	return instance, nil
}

// pluginBinary builds the plugin p from its tree, or takes the binary an earlier build of the same
// sources left in the store (D-STORE-4), and says which bytes run.
func pluginBinary(ctx context.Context, p servingPlugin) (string, error) {
	built, err := buildcache.Build(ctx, buildcache.Request{SrcDir: p.Dir, Name: p.Key})
	if err != nil {
		return "", fmt.Errorf("plugin %s: %w", p.Key, err)
	}
	fmt.Fprintf(invocationLog{}, "plugin %s: %s, built from %s\n", p.Key, built.Digest, p.Dir)
	return built.ViewPath, nil
}

// providerIn is the provider of the plugin p for a word as a document writes it.
func providerIn(ctx context.Context, p servingPlugin, role ProviderClass, word string) (provider, error) {
	written := slices.Index(p.Words, spec.Key(string(role)+":"+word))
	if written < 0 {
		return provider{}, fmt.Errorf("plugin %s does not serve %s:%s", p.Key, role, word)
	}
	instance, err := plugins.run(ctx, p)
	if err != nil {
		return provider{}, err
	}
	key := p.Provide[written]
	if _, served := instance.methods[key]; !served {
		return provider{}, fmt.Errorf("plugin %s states %s in its document and does not serve it", p.Key, key)
	}
	return provider{pluginInstance: instance, plugin: p.Key, key: key}, nil
}
