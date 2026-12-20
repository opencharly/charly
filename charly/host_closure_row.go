package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// closureCallKey is the one key whose call may ask core for the plugin closure: the `box` command,
// whose `validate` prints it (DESIGN §4.6, D-PLUG-6). Any other call is denied (D-PROTO-12).
const closureCallKey = "subcommand:box"

// hostClosureRow answers the host `closure` row: the plugin closure of the call's project as core
// resolved it, one entry per plugin (#ClosureOutput, D-PLUG-6). The project is the one core
// recorded for the call, never one the plugin names; a project that declares no plugin answers an
// empty list.
func hostClosureRow(ctx context.Context, _ []byte, headerJSON []byte) ([]byte, error) {
	var h struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return nil, fmt.Errorf("closure: decode call header: %w", err)
	}
	rec, ok := hostCoreCallByID(h.CallID)
	if !ok || rec.Project == "" {
		return nil, fmt.Errorf("closure: call %q is not a core-issued call with a project (D-PROTO-12)", h.CallID)
	}
	if rec.Key != closureCallKey {
		return nil, fmt.Errorf("closure: call %q serves %s, not %s (D-PROTO-12)", h.CallID, rec.Key, closureCallKey)
	}
	caller := hostCallerFrom(ctx)
	if caller == "" || !hostCallerProvides(caller, rec.Key) {
		return nil, fmt.Errorf("closure: caller %q does not serve the call's key %s", caller, rec.Key)
	}
	root := hostProjectRoot(rec.Project)
	if root == "" {
		return nil, fmt.Errorf("closure: no project root recorded for %s", rec.Project)
	}
	out, err := projectClosure(root)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// projectClosure resolves the plugin closure of the project at root: the plugins the system
// configuration and the project's own documents and imports declare (D-PLUG-4, D-PLUG-5), how each
// runs (D-CORE-4), and whether a word the project writes resolves to it — judged by the one word
// walk, reached through the loader seam (D-VAL-16). One authored walk of the project gives both its
// declarations and its written words; the effective configuration is never read, because it
// already carries the system file merged over the project and would report a system plugin as a
// declaration of the project.
func projectClosure(root string) (spec.ClosureOutput, error) {
	data, err := os.ReadFile(filepath.Join(root, spec.UnifiedFileName))
	if err != nil {
		return spec.ClosureOutput{}, fmt.Errorf("closure: reading %s: %w", root, err)
	}
	lp, err := hostWalkProject(root, data)
	if err != nil {
		return spec.ClosureOutput{}, fmt.Errorf("closure: walking %s: %w", root, err)
	}
	system, err := requireProjectLoader().SystemPlugins()
	if err != nil {
		return spec.ClosureOutput{}, fmt.Errorf("closure: the system configuration: %w", err)
	}
	out, err := closureOf(lp, system)
	if err != nil {
		return out, err
	}
	used, err := requireProjectLoader().UsedPlugins(writtenWords(lp), out.Plugin)
	if err != nil {
		return out, fmt.Errorf("closure: %w", err)
	}
	out.Plugin = used
	return out, nil
}

// writtenWords returns the plugin words each document of the walked project writes, keyed by the
// document, as the walk parsed them (#ParsedProject.words), the imports' documents included.
func writtenWords(lp spec.LoadedProject) map[string][]spec.WordUse {
	words := map[string][]spec.WordUse{}
	var collect func(p spec.LoadedProject)
	collect = func(p spec.LoadedProject) {
		for _, d := range p.Docs {
			if len(d.Project.Words) > 0 {
				words[d.SrcLabel] = append(words[d.SrcLabel], d.Project.Words...)
			}
		}
		for _, ns := range p.Namespaces {
			if ns != nil && !ns.Ref {
				collect(ns.Project)
			}
		}
	}
	collect(lp)
	return words
}

// declaredPlugins returns the `plugin:` declarations the documents of one walked project write
// themselves, read from each document's reserved directives — the same decode the walk's
// materialization performs.
func declaredPlugins(p spec.LoadedProject) (map[string]spec.PluginRef, error) {
	decls := map[string]spec.PluginRef{}
	for _, d := range p.Docs {
		if len(d.Directives) == 0 {
			continue
		}
		var sub spec.UnifiedFile
		if err := yaml.Unmarshal(d.Directives, &sub); err != nil {
			return nil, fmt.Errorf("closure: %s: decoding directives: %w", d.SrcLabel, err)
		}
		for name, ref := range sub.Plugin {
			decls[name] = ref
		}
	}
	return decls, nil
}

// systemRoot names the declarations of the system configuration a native package installs in a
// closure entry's `via` path (D-PLUG-5): a system entry reads `[system, <word>]`, so it is never
// the project's own declaration.
const systemRoot spec.Name = "system"

// closureOf walks the system configuration's `plugin:`, the walked project's own `plugin:`, each
// import's `plugin:` under its namespace, and, recursively, each plugin's own repository document at
// its release (D-PLUG-4), returning one entry per plugin with every path of declarations that
// brought it in (D-PLUG-8). A plugin both the system and the project declare keeps both paths.
func closureOf(lp spec.LoadedProject, system map[string]spec.PluginRef) (spec.ClosureOutput, error) {
	out := spec.ClosureOutput{Plugin: []spec.ClosurePlugin{}}
	index := map[string]int{}
	embedded := embeddedModules()
	var walk func(decls map[string]spec.PluginRef, via []spec.Name) error
	walk = func(decls map[string]spec.PluginRef, via []spec.Name) error {
		for _, name := range sortedKeys(decls) {
			p := decls[name]
			repo, _ := spec.NormalizeRepoSpec(string(p.Repo))
			at := append(append([]spec.Name{}, via...), spec.Name(name))
			key := repo + "@" + string(p.Release)
			if i, seen := index[key]; seen {
				out.Plugin[i].Via = append(out.Plugin[i].Via, at)
				if p.Digest != "" {
					out.Plugin[i].Run = "binary"
				}
				continue
			}
			doc, dir, err := pluginRepoDocument(repo, string(p.Release))
			if err != nil {
				return fmt.Errorf("closure: plugin %s: %w", strings.Join(namesOf(at), "."), err)
			}
			entry := spec.ClosurePlugin{
				Word:    spec.Name(strings.TrimPrefix(path.Base(repo), "plugin-")),
				Repo:    spec.Repo(repo),
				Release: p.Release,
				Via:     [][]spec.Name{at},
				Provide: doc.provide(),
				Run:     runOf(embedded, repo, string(p.Release), p.Digest != ""),
			}
			if _, overridden, oerr := repoOverrideRootFor(repo); oerr != nil {
				return oerr
			} else if overridden {
				entry.Release = ""
				entry.Override = spec.Text(dir)
				entry.Run = "binary"
			}
			index[key] = len(out.Plugin)
			out.Plugin = append(out.Plugin, entry)
			if err := walk(doc.Plugin, at); err != nil {
				return err
			}
		}
		return nil
	}
	var walkProject func(p spec.LoadedProject, via []spec.Name) error
	walkProject = func(p spec.LoadedProject, via []spec.Name) error {
		decls, err := declaredPlugins(p)
		if err != nil {
			return err
		}
		if err := walk(decls, via); err != nil {
			return err
		}
		mounts := make([]*spec.NamespaceMount, 0, len(p.Namespaces))
		for _, ns := range p.Namespaces {
			if ns != nil && !ns.Ref {
				mounts = append(mounts, ns)
			}
		}
		sort.Slice(mounts, func(i, j int) bool { return mounts[i].Alias < mounts[j].Alias })
		for _, ns := range mounts {
			if err := walkProject(ns.Project, append(append([]spec.Name{}, via...), spec.Name(ns.Alias))); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(system, []spec.Name{systemRoot}); err != nil {
		return out, err
	}
	if err := walkProject(lp, nil); err != nil {
		return out, err
	}
	return out, nil
}

// embeddedModules maps each module this binary embeds to its version, from the build info.
func embeddedModules() map[string]string {
	mods := map[string]string{}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			mods[d.Path] = d.Version
		}
	}
	return mods
}

// runOf answers how a declared plugin runs (D-CORE-4): in charly's own process only when the binary
// embeds that exact module at that exact release — a plugin candy's module version
// `v0.YYYYDDD.HHMM` is its repository release `vYYYY.DDD.HHMM` — and no declaration of it carries a
// digest, which names the release's image and so is pulled, never matched to an embedded plugin; as
// its own binary otherwise.
func runOf(embedded map[string]string, repo, release string, digested bool) string {
	if digested {
		return "binary"
	}
	word := path.Base(repo)
	module := repo + "/candy/" + word
	if v, ok := embedded[module]; ok && v == moduleVersionOf(release) {
		return "in_process"
	}
	return "binary"
}

// moduleVersionOf turns a release tag `vYYYY.DDD.HHMM` into the plugin candy module's version
// `v0.YYYYDDD.<HHMM as a number>`: a semantic version's patch carries no leading zero, so the
// release `v2026.351.0103` is the module `v0.2026351.103`. Any other tag has no module version
// and matches nothing.
func moduleVersionOf(release string) string {
	parts := strings.Split(strings.TrimPrefix(release, "v"), ".")
	if len(parts) != 3 || len(parts[0]) != 4 || len(parts[1]) != 3 || len(parts[2]) != 4 {
		return ""
	}
	for _, p := range parts {
		if strings.Trim(p, "0123456789") != "" {
			return ""
		}
	}
	patch, _ := strconv.Atoi(parts[2])
	return "v0." + parts[0] + parts[1] + "." + strconv.Itoa(patch)
}

func sortedKeys(m map[string]spec.PluginRef) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// pluginRepoDoc is what the closure reads from a plugin's repository document: the plugins it
// declares for itself and the registry keys its nodes provide.
type pluginRepoDoc struct {
	Plugin map[string]spec.PluginRef
	Nodes  map[string]yaml.Node
}

// provide lists the `<class>:<word>` keys every node of the document provides, sorted.
func (d pluginRepoDoc) provide() []spec.Key {
	keys := []spec.Key{}
	for _, n := range d.Nodes {
		var node struct {
			Provide map[string]map[string]any `yaml:"provide"`
		}
		if n.Decode(&node) != nil {
			continue
		}
		for class, words := range node.Provide {
			for w := range words {
				keys = append(keys, spec.Key(class+":"+w))
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// pluginRepoDocument reads a plugin's repository document at a release (or its override tree).
func pluginRepoDocument(repo, release string) (pluginRepoDoc, string, error) {
	dir, err := coreEnsureRepoDownloaded(repo, release)
	if err != nil {
		return pluginRepoDoc{}, "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, spec.UnifiedFileName))
	if err != nil {
		return pluginRepoDoc{}, dir, fmt.Errorf("%s:%s: reading its document: %w", repo, release, err)
	}
	var raw map[string]yaml.Node
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return pluginRepoDoc{}, dir, fmt.Errorf("%s:%s: decoding its document: %w", repo, release, err)
	}
	doc := pluginRepoDoc{Nodes: map[string]yaml.Node{}}
	for k, v := range raw {
		if k == "plugin" {
			if err := v.Decode(&doc.Plugin); err != nil {
				return doc, dir, fmt.Errorf("%s:%s: decoding its plugin: %w", repo, release, err)
			}
			continue
		}
		doc.Nodes[k] = v
	}
	return doc, dir, nil
}

func namesOf(ns []spec.Name) []string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = string(n)
	}
	return s
}
