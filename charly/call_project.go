package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// callProject is the project of a command, and of every call made for it: that of the directory it was typed in or a
// plugin started it in, as the documents stand when it begins (D-PROTO-16, D-PROTO-25).
type callProject struct {
	dir string
	// registered has the plugins of the project, or unread says why it cannot be read.
	registered *projectRegistry
	unread     error
	// digest is that of the loaded project (D-LOAD-4), empty while none is loaded.
	digest spec.Digest
	// outcome is set once the load is over. A plugin that asks for the project sooner is refused: nothing is resolved
	// before all of it is validated (D-ROLE-8).
	outcome atomic.Pointer[loadOutcome]
	// messages are what the apis of each plugin take, by its key: whose module one imports, the project says.
	messages   map[string]*apiMessages
	messagesMu sync.Mutex
}

// loadOutcome is what became of the load of a project.
type loadOutcome struct {
	project *loadedProject
	err     error
}

type projectKey struct{}

// withProject is ctx for the calls of a command in this project.
func withProject(ctx context.Context, p *callProject) context.Context {
	return context.WithValue(ctx, projectKey{}, p)
}

// projectOf is the project of the call that ctx belongs to. A call outside every command has none.
func projectOf(ctx context.Context) *callProject {
	if p, ok := ctx.Value(projectKey{}).(*callProject); ok {
		return p
	}
	return &callProject{unread: errors.New("no command made this call, so it is of no project")}
}

// projectHere is the project charly was started in: its plugins bring the commands, so it is read before the command
// line is parsed.
func projectHere(ctx context.Context) *callProject {
	dir, err := os.Getwd()
	if err != nil {
		return &callProject{unread: err}
	}
	return projectIn(ctx, dir)
}

// projectIn is the project of a directory.
func projectIn(ctx context.Context, dir string) *callProject {
	registered, err := readProject(ctx, dir)
	return &callProject{dir: dir, registered: registered, unread: err}
}

// readProject reads the project of a directory, which is the local document alone outside one (D-PLUG-5). A test reads
// another one in its place.
var readProject = func(ctx context.Context, dir string) (*projectRegistry, error) {
	local, err := localDocument()
	if err != nil {
		return nil, err
	}
	root, err := projectRoot(dir)
	if err != nil {
		return nil, err
	}
	return openProject(root, local, builtinPlugins, gitRepoSource(ctx), fetchProject(ctx))
}

// commands are those somebody can type in the project, or those of the built-in plugins alone when it cannot be read.
func (p *callProject) commands() (map[string]commandServing, error) {
	registered := p.registered
	if p.unread != nil {
		var err error
		if registered, err = builtinsAlone(builtinPlugins); err != nil {
			return nil, err
		}
	}
	return registered.commands(), nil
}

// serves is the plugin that serves an api for a caller in the project (D-PLUG-8).
func (p *callProject) serves(caller string, api spec.Key) (servingPlugin, error) {
	if p.unread != nil {
		return servingPlugin{}, p.unread
	}
	return p.registered.serves(caller, api)
}

// messagesOf is what the apis of a plugin take and answer in the project.
func (p *callProject) messagesOf(plugin servingPlugin) *apiMessages {
	p.messagesMu.Lock()
	defer p.messagesMu.Unlock()
	if p.messages[plugin.Key] == nil {
		if p.messages == nil {
			p.messages = map[string]*apiMessages{}
		}
		p.messages[plugin.Key] = apiMessagesOf(plugin, p.serves)
	}
	return p.messages[plugin.Key]
}

// load loads and validates the project, in the calls of ctx, and keeps what became of it.
func (p *callProject) load(ctx context.Context) {
	loaded, err := p.loaded(ctx)
	p.outcome.Store(&loadOutcome{project: loaded, err: err})
}

func (p *callProject) loaded(ctx context.Context) (*loadedProject, error) {
	if p.unread != nil {
		return nil, p.unread
	}
	local, err := localDocument()
	if err != nil {
		return nil, err
	}
	if p.registered.Scopes[0].Project.Key == local {
		return nil, noProjectError{p.dir}
	}
	loaded, err := p.registered.load(local, askKind)
	if err != nil {
		return nil, err
	}
	p.digest = loaded.Digest
	return loaded, loaded.validateKept(ctx)
}

// valid is the validated project, for a request of a plugin that needs a node of it.
func (p *callProject) valid(request string) (*loadedProject, error) {
	done := p.outcome.Load()
	if done == nil {
		return nil, fmt.Errorf("%s: the project is not validated yet", request)
	}
	if done.err != nil {
		// All of it as one text: an error of a kind inside would answer for the rest.
		return nil, callerror.Errorf("unmet", "%s: the project is not valid:\n%s", request, done.err)
	}
	return done.project, nil
}

// outside says whether the command runs in no project.
func (p *callProject) outside() bool {
	done, none := p.outcome.Load(), noProjectError{}
	return done != nil && errors.As(done.err, &none)
}

// noProjectError says that a directory is in no project, which a command may be started in (D-PLUG-5).
type noProjectError struct{ dir string }

func (e noProjectError) Error() string {
	return fmt.Sprintf("%s is in no project: no %s with `repo:` stands in it or above it", e.dir, spec.UnifiedFileName)
}
