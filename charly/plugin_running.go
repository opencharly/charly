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
	return openProject(root, local, builtinPlugins, gitRepoSource(context.Background()), fetchProject(context.Background()))
})

// projectOfCommands is the project whose commands this process has: thisProject, or the built-in plugins alone when that
// cannot be read, and then unread says why.
func projectOfCommands() (registered *projectRegistry, unread, err error) {
	if registered, unread = thisProject(); unread != nil {
		registered, err = builtinsAlone(builtinPlugins)
	}
	return registered, unread, err
}

// builtinsAlone registers the built-in plugins without a project. An override of the repository of one still
// serves its words (D-REF-9).
func builtinsAlone(builtin []builtinPlugin) (*projectRegistry, error) {
	return registerProjects(&project{}, builtin, gitRepoSource(context.Background()))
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

// noProjectError says that a directory is in no project, which a command may be started in (D-PLUG-5).
type noProjectError struct{ dir string }

func (e noProjectError) Error() string {
	return fmt.Sprintf("%s is in no project: no %s with `repo:` stands in it or above it", e.dir, spec.UnifiedFileName)
}

// outsideProject says whether this process was started in no project.
func outsideProject() bool {
	done, none := outcome.Load(), noProjectError{}
	return done != nil && errors.As(done.err, &none)
}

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
		return nil, errors.Join(err, noProjectError{dir})
	}
	loaded, err := registered.load(local, askKind)
	if err != nil {
		return nil, err
	}
	setActiveProjectDigest(string(loaded.Digest))
	return loaded, loaded.validateKept(ctx)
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

// runningPlugins holds one running instance of each `(repo, rev)` (D-PLUG-8). One that failed to start is not
// started again (D-PROTO-4).
type runningPlugins struct {
	instances sharedWork[string, *pluginInstance]
}

var plugins = &runningPlugins{}

// run is the plugin p, started on the first call to it. Other calls to it wait.
func (r *runningPlugins) run(ctx context.Context, p servingPlugin) (*pluginInstance, error) {
	instance, err := r.instances.get(ctx, p.Key, func(ctx context.Context) (*pluginInstance, error) { return startPlugin(ctx, p) })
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
	instance.api = apiMessagesOf(p, func(caller string, api spec.Key) (servingPlugin, error) {
		project, err := thisProject()
		if err != nil {
			return servingPlugin{}, err
		}
		return project.serves(caller, api)
	})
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
