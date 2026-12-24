package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/opencharly/sdk/buildcache"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// localDocument is the document of this host.
func localDocument() (string, error) {
	config, err := storeroot.Dir(storeroot.RootConfig)
	return filepath.Join(config, spec.UnifiedFileName), err
}

// thisProject is the project this process was started in, read once: its plugins bring the commands, so
// it is needed before the command line is parsed.
var thisProject = sync.OnceValues(func() (*projectRegistry, error) {
	local, err := localDocument()
	if err != nil {
		return nil, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := projectRoot(dir)
	if err != nil {
		return nil, err
	}
	return openProject(root, local, builtinPlugins, gitRepoSource, fetchProject)
})

// builtinsAlone registers the built-in plugins without a project. An override of the repository of one still
// serves its words (D-REF-9).
func builtinsAlone(builtin []builtinPlugin) (*projectRegistry, error) {
	return registerProjects(&project{}, builtin, gitRepoSource)
}

// loadOutcome is what became of the load of this process's project.
type loadOutcome struct {
	project *loadedProject
	err     error
}

// outcome is set once the load is over. A plugin that asks for the project sooner is refused: nothing is
// resolved before all of it is validated (D-ROLE-8).
var outcome atomic.Pointer[loadOutcome]

// thisLoad is thisProject loaded and validated, once.
var thisLoad = sync.OnceValues(func() (*loadedProject, error) {
	loaded, err := loadThis(context.Background())
	outcome.Store(&loadOutcome{project: loaded, err: err})
	return loaded, err
})

func loadThis(ctx context.Context) (*loadedProject, error) {
	registered, err := thisProject()
	if err != nil {
		return nil, err
	}
	local, err := localDocument()
	if err != nil {
		return nil, err
	}
	if registered.Scopes[0].Project.Key == local {
		dir, err := os.Getwd()
		return nil, errors.Join(err, fmt.Errorf("%s is in no project: no %s with `repo:` stands in it or above it", dir, spec.UnifiedFileName))
	}
	loaded, err := registered.load(local, askKind)
	if err != nil {
		return nil, err
	}
	nodes, deployments := map[string]bool{}, map[string]string{}
	for ref, n := range loaded.named {
		nodes[string(ref)] = true
		if n.deployment() {
			deployments[string(ref)] = string(n.word())
		}
	}
	recordProjectNodes(string(loaded.Digest), nodes)
	recordProjectDeployKinds(string(loaded.Digest), deployments)
	setActiveProjectDigest(string(loaded.Digest))
	store, err := storekit.OpenStore(loadStoreName)
	if err != nil {
		return nil, err
	}
	return loaded, loaded.validate(ctx, store)
}

// projectOfCall is the validated project of this process, for a request of a plugin that needs a node of it.
func projectOfCall(request string) (*loadedProject, error) {
	done := outcome.Load()
	if done == nil {
		return nil, fmt.Errorf("%s: the project is not validated yet", request)
	}
	if done.err != nil {
		// All of it as one text: an error of a kind inside would answer for the rest.
		return nil, callerror.Errorf("unmet", "%s: the project is not valid:\n%s", request, done.err)
	}
	return done.project, nil
}

// askKind calls the method of a kind on the plugin that serves it. A kind without rules of its own leaves
// `validate` out of its description, and core does not call it (D-ROLE-1): it has nothing to say.
func askKind(ctx context.Context, p servingPlugin, method, kind string, identity spec.Ref, in, out any) error {
	prov, err := providerIn(ctx, p, ClassKind, kind)
	if err != nil {
		return err
	}
	if method == opValidate && !prov.serves(method) {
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

// runningPlugin is one plugin of this process, or why it did not start. One that failed is not started again
// (D-PROTO-4). Both are set once started is closed.
type runningPlugin struct {
	started  chan struct{}
	instance *pluginInstance
	err      error
}

// runningPlugins holds one running instance of each `(repo, rev)` (D-PLUG-8).
type runningPlugins struct {
	mu    sync.Mutex
	byKey map[string]*runningPlugin
}

var plugins = &runningPlugins{byKey: map[string]*runningPlugin{}}

// run is the plugin p, started on the first call to it. Other calls to it wait.
func (r *runningPlugins) run(ctx context.Context, p servingPlugin) (*pluginInstance, error) {
	r.mu.Lock()
	running := r.byKey[p.Key]
	if running != nil {
		r.mu.Unlock()
		select {
		case <-running.started:
			return running.instance, running.err
		case <-ctx.Done():
			return nil, fmt.Errorf("plugin %s: %w", p.Key, ctx.Err())
		}
	}
	running = &runningPlugin{started: make(chan struct{})}
	r.byKey[p.Key] = running
	r.mu.Unlock()
	running.instance, running.err = startPlugin(ctx, p)
	close(running.started)
	return running.instance, running.err
}

// Close stops every plugin process, all at once. One that is still starting ends with this process, whose end
// closes its sockets.
func (r *runningPlugins) Close() {
	r.mu.Lock()
	running := r.byKey
	r.byKey = map[string]*runningPlugin{}
	r.mu.Unlock()
	var stopping sync.WaitGroup
	for _, p := range running {
		select {
		case <-p.started:
			if p.instance != nil && p.instance.stop != nil {
				stopping.Go(p.instance.stop)
			}
		default:
		}
	}
	stopping.Wait()
}

// startPlugin starts the plugin p, or takes the copy the binary carries.
func startPlugin(ctx context.Context, p servingPlugin) (*pluginInstance, error) {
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
	if p.Dir == "" {
		return "", fmt.Errorf("plugin %s runs in the charly process and has no binary of its own", p.Key)
	}
	built, err := buildcache.Build(ctx, buildcache.Request{SrcDir: p.Dir, Name: p.Key})
	if err != nil {
		return "", fmt.Errorf("plugin %s: %w", p.Key, err)
	}
	fmt.Fprintf(os.Stderr, "plugin %s: %s, built from %s\n", p.Key, built.Digest, p.Dir)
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
