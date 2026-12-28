package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opencharly/spec/spec"
)

// openProject reads and registers the project in dir, so that a word can be resolved to its plugin
// before any document is judged: a command that reports what is wrong with a project has to start in it.
// Outside a project dir is empty, and the local document stands in its place (D-PLUG-5).
func openProject(dir, local string, builtin []builtinPlugin, src repoSource, fetch projectFetch) (*projectRegistry, error) {
	if dir == "" {
		root, err := localProject(local)
		if err != nil {
			return nil, err
		}
		return registerProjects(root, builtin, src)
	}
	r, unread, err := openWhatReads(dir, builtin, src, fetch)
	if err := errors.Join(unread, err); err != nil {
		return nil, err
	}
	return r, nil
}

// openWhatReads is the project in dir with what can be read of it and of its plugins, and what cannot.
func openWhatReads(dir string, builtin []builtinPlugin, src repoSource, fetch projectFetch) (r *projectRegistry, unread, err error) {
	root, unread := readProjects(dir, src, fetch)
	if root == nil || len(root.Files) == 0 {
		return nil, nil, unread
	}
	r, lost := registerProjects(root, builtin, src)
	return r, errors.Join(unread, lost), nil
}

// localProject is the local document as the project of a host that has none: its own words and its
// `plugin:`, without its imports. A host without the document is a project that declares nothing.
func localProject(file string) (*project, error) {
	p := &project{Key: file, Dir: filepath.Dir(file), Imports: map[string]*project{}}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	if p.Head, err = readHead(data); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	p.Head.Import, p.Head.Discover = nil, nil
	p.Files = []projectFile{{Name: filepath.Base(file), Data: data}}
	return p, nil
}

// serving is the plugin a word of the root project, or a command typed in it, resolves to (D-PLUG-8).
func (r *projectRegistry) serving(word spec.Key) (servingPlugin, error) {
	return resolveWord(r.Scopes[0].Words, r.builtins(), word)
}

// servingIn is the plugin a word that p writes resolves to, wherever its node is realized (D-REF-6).
func (r *projectRegistry) servingIn(p *project, word spec.Key) (servingPlugin, error) {
	at := slices.IndexFunc(r.Scopes, func(s *projectScope) bool { return s.Project == p })
	return resolveWord(r.Scopes[at].Words, r.builtins(), word)
}

// serves is the plugin a word resolves to in a call of the plugin caller: a plugin resolves its own
// `plugin:` as a project does its own, whatever the project of the call declares (D-PLUG-8).
func (r *projectRegistry) serves(caller string, word spec.Key) (servingPlugin, error) {
	for _, s := range r.Scopes {
		if slices.ContainsFunc(s.Words.Own, func(p servingPlugin) bool { return p.Key == caller }) {
			return resolveWord(s.Words, r.builtins(), word)
		}
	}
	var s wordScope
	for _, p := range slices.Concat(r.Reached, r.builtins()) {
		if p.Key == caller {
			s.Own = []servingPlugin{p}
			break
		}
	}
	if s.Own == nil {
		return servingPlugin{}, fmt.Errorf("plugin %s is no plugin of this load", caller)
	}
	reached := map[string]bool{caller: true}
	for grown := true; grown; {
		grown = false
		for i, d := range r.Decls {
			direct, through := false, false
			for _, o := range d.Paths {
				direct = direct || o.Origin.Owner == caller
				through = through || reached[o.Origin.Owner]
			}
			if through && !reached[d.key()] {
				grown, reached[d.key()] = true, true
				s.Reached = append(s.Reached, r.Reached[i])
				if direct {
					s.Declared = append(s.Declared, r.Reached[i])
				}
			}
		}
	}
	return resolveWord(s, r.builtins(), word)
}

// commandServing is what a command typed in the root project resolves to: the plugin that serves it, or
// why none does.
type commandServing struct {
	Plugin servingPlugin
	Err    error
}

// commands are the subcommands a user can type in the root project. One that two revs serve, and that
// the project does not choose between, stays a command and says so when it is typed.
func (r *projectRegistry) commands() map[string]commandServing {
	out := map[string]commandServing{}
	s := r.Scopes[0].Words
	for _, plugins := range [][]servingPlugin{s.Own, s.Declared, s.Reached, r.builtins()} {
		for _, p := range plugins {
			for _, key := range p.Words {
				role, word, _ := strings.Cut(string(key), ":")
				if role != "subcommand" {
					continue
				}
				if _, ok := out[word]; !ok {
					plugin, err := r.serving(key)
					out[word] = commandServing{Plugin: plugin, Err: err}
				}
			}
		}
	}
	return out
}
