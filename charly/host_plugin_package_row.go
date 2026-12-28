package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// candyPackages is what a plugin's candy declares of the OS packages the plugin runs on (D-CANDY-6).
type candyPackages struct {
	Package  []spec.PackageEntry `yaml:"package"`
	Override map[string]struct {
		Package []spec.PackageEntry `yaml:"package"`
	} `yaml:"os_override"`
}

// packagesOf reads the packages of a plugin's candy.
func packagesOf(candy yaml.Node) (p candyPackages, err error) {
	return p, candy.Decode(&p)
}

// on are the names of the packages on a host of the given family, nearest name first: the first name with an override
// applies, and its packages come beside the candy's own (D-CANDY-6, D-SRC-2).
func (p candyPackages) on(family []string) ([]spec.OsPackage, error) {
	entries := p.Package
	for _, name := range family {
		if override, ok := p.Override[name]; ok {
			entries = slices.Concat(entries, override.Package)
			break
		}
	}
	var names []spec.OsPackage
	for _, e := range entries {
		if strings.Contains(e.Name(), ":") {
			return nil, fmt.Errorf("its candy names %s, which is no package of an operating system (D-CANDY-6)", e.Name())
		}
		if name := spec.OsPackage(e.Name()); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// hostFamily is what the system of this host says of itself: its own name, then those it derives from (D-CANDY-6).
var hostFamily = func() ([]string, error) {
	host, err := hostenv.DetectHostDistro()
	if err != nil {
		return nil, err
	}
	return append([]string{host.ID}, host.IDLike...), nil
}

// hostPluginPackageRow answers `get plugin_package`: the OS packages each plugin needs on this host, by the repository
// of the plugin, or an error and never a part of them (D-PROTO-23).
func hostPluginPackageRow(ctx context.Context, headerJSON []byte) (spec.PluginPackageSet, error) {
	const store = "plugin_package"
	call, err := servedCall(ctx, "get "+store, headerJSON)
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	family, err := hostFamily()
	if err != nil {
		return nil, callerror.Errorf("unavailable", "%s: %s", store, err)
	}
	local, err := localDocument()
	if err != nil {
		return nil, err
	}
	root, err := projectRoot(projectOf(ctx).dir)
	if err != nil {
		return nil, callerror.Errorf("invalid", "%s: %s", store, err)
	}
	out, err := pluginPackages(root, local, family, builtinPlugins, gitRepoSource(ctx), fetchProject(ctx))
	if ended := ctx.Err(); ended != nil {
		return nil, fmt.Errorf("%s: %w", store, ended)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", store, err)
	}
	return out, nil
}

// pluginPackages are the packages of every plugin that D-STORE-9 names: those that run for the project in root, "" for
// none, and for the local document.
func pluginPackages(root, local string, family []string, builtin []builtinPlugin, src repoSource, fetch projectFetch) (spec.PluginPackageSet, error) {
	host, err := localProject(local)
	if err != nil {
		return nil, callerror.Errorf("invalid", "%s", err)
	}
	onHost, unregistered := registerProjects(host, builtin, src)
	running, err := onHost.running(unregistered)
	if err != nil {
		return nil, err
	}
	drivers, err := onHost.selectedDrivers()
	if err != nil {
		return nil, err
	}
	running = append(running, drivers...)
	if running, err = onHost.withAPIs(running); err != nil {
		return nil, err
	}
	if root != "" {
		here, unread, err := openWhatReads(root, builtin, src, fetch)
		if err != nil {
			return nil, callerror.Errorf("invalid", "%s", err)
		}
		plugins, err := here.running(unread)
		if err != nil {
			return nil, err
		}
		if plugins, err = here.withAPIs(plugins); err != nil {
			return nil, err
		}
		running = append(running, plugins...)
	}
	out := spec.PluginPackageSet{}
	for _, p := range running {
		names, err := p.Packages.on(family)
		if err != nil {
			return nil, callerror.Errorf("invalid", "%s: %s", p.Key, err)
		}
		repo := string(reportedRepo(p.Of))
		needs := append(slices.Clone(out[repo].Package), names...)
		slices.Sort(needs)
		out[repo] = spec.PluginPackage{Package: append([]spec.OsPackage{}, slices.Compact(needs)...)}
	}
	return out, nil
}

// running are the plugins of the closure of the project r was opened on, its own plugin candies, and the built-in
// plugins that serve a command or a word the project writes. defects is what the registration of r found wrong.
func (r *projectRegistry) running(defects error) ([]servingPlugin, error) {
	if r != nil && len(r.Lost) > 0 {
		lost := make([]error, 0, len(r.Lost))
		for _, l := range r.Lost {
			lost = append(lost, l.Err)
		}
		return nil, callerror.Errorf("unavailable", "%s", errors.Join(lost...))
	}
	if defects == nil {
		defects = r.parse()
	}
	if defects != nil {
		return nil, callerror.Errorf("invalid", "%s", defects)
	}
	plugins := slices.Concat(r.Scopes[0].Words.Own, r.Reached)
	for _, b := range r.Builtin {
		if slices.ContainsFunc(b.Provide, func(k spec.Key) bool { return strings.HasPrefix(string(k), string(ClassCommand)+":") }) {
			plugins = append(plugins, b.servingPlugin)
		}
	}
	for _, s := range r.Scopes {
		s.Words.Docs = s.Project.Words
		rows, err := resolveWords(s.Words, r.builtins())
		if err != nil {
			return nil, callerror.Errorf("invalid", "%s", err)
		}
		for _, row := range rows {
			plugins = append(plugins, row.Plugin)
		}
	}
	return plugins, nil
}

// withAPIs are the plugins and those that serve an api one of them calls, each once. An api that nothing serves has no
// plugin whose packages could be missing.
func (r *projectRegistry) withAPIs(plugins []servingPlugin) ([]servingPlugin, error) {
	var all []servingPlugin
	seen := map[string]bool{}
	for next := plugins; len(next) > 0; next = next[1:] {
		p := next[0]
		if seen[p.Key] {
			continue
		}
		seen[p.Key] = true
		all = append(all, p)
		for _, api := range p.APIs {
			owner, err := r.serves(p.Key, spec.Key(string(ClassAPI)+":"+string(api)))
			if errors.Is(err, errUnserved) {
				continue
			}
			if err != nil {
				return nil, callerror.Errorf("invalid", "%s: the api %s %s", p.Key, api, err)
			}
			next = append(next, owner)
		}
	}
	return all, nil
}

// selectedDrivers are the plugins of the drivers the host selects, one of each subsystem that the local document r was
// opened on gives a driver (D-DRV-1).
func (r *projectRegistry) selectedDrivers() ([]servingPlugin, error) {
	subsystems, err := r.Scopes[0].Project.kinds.document.LookupPath(cue.MakePath(cue.Str("driver").Optional())).Fields(cue.Optional(true))
	if err != nil {
		return nil, err
	}
	var plugins []servingPlugin
	for subsystems.Next() {
		word, err := r.selectedDriver(subsystems.Selector().Unquoted())
		if err != nil {
			return nil, err
		}
		p, err := r.serving(spec.Key("driver:" + word))
		if errors.Is(err, errUnserved) {
			continue
		}
		if err != nil {
			return nil, callerror.Errorf("invalid", "the driver %s %s", word, err)
		}
		plugins = append(plugins, p)
	}
	return plugins, nil
}
