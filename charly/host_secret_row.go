package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"cuelang.org/go/cue"
	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// secretsOf are the secrets a node needs or uses, each with the host file its `use:` entry names, if any.
func secretsOf(n yaml.Node) map[spec.Name]spec.HostPath {
	secrets := map[spec.Name]spec.HostPath{}
	m := manifestOf(n)
	for _, written := range []map[string]yaml.Node{m.Need, m.Use} {
		var entries map[spec.Name]struct {
			Src spec.HostPath `yaml:"src"`
		}
		entry, ok := written["secret"]
		if !ok || entry.Decode(&entries) != nil {
			continue
		}
		for name, e := range entries {
			secrets[name] = e.Src
		}
	}
	return secrets
}

// hostSecretRow answers `get secret`: the value the selected secret driver has, or that of the host file which a `use:`
// entry names in its place. The entry of the deployment the call is for counts before that of the plugin's candy
// (D-SEC-1, D-CAP-10).
func hostSecretRow(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error) {
	call, err := servedCall(ctx, "get secret", headerJSON)
	if err != nil {
		return "", err
	}
	ctx, end := call.within(ctx)
	defer end()
	src, err := call.secretFile(name)
	if err != nil {
		return "", err
	}
	if src == "" {
		driver, err := driverOf(ctx, secretStore)
		if err != nil {
			return "", fmt.Errorf("secret %q: %w", name, err)
		}
		return readSecretFrom(ctx, driver, name)
	}
	file, err := onHost(src)
	if err != nil {
		return "", fmt.Errorf("secret %q: %w", name, err)
	}
	value, err := os.ReadFile(string(file))
	if errors.Is(err, fs.ErrNotExist) {
		return "", callerror.Errorf("unmet", "secret %q: this host has no %s", name, src)
	}
	if err != nil {
		return "", callerror.Errorf("unavailable", "secret %q: %s", name, err)
	}
	return spec.Base64(base64.StdEncoding.EncodeToString(value)), nil
}

// secretFile is the host file that holds a secret for the call, empty when the secret driver holds it.
func (c hostCoreCall) secretFile(name spec.Name) (spec.HostPath, error) {
	if c.Identity != "" {
		load, n, err := c.node("get secret", spec.Ref(c.Identity))
		if err != nil {
			return "", err
		}
		if n != nil && n.deployment() {
			if src := load.secretFile(n, name); src != "" {
				return src, nil
			}
		}
	}
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return hostCallerSecrets[c.Caller][name], nil
}

// secretFile is the host file that a deployment names for a secret, in its own `use:` or in that of its box or of a
// candy, which are its uses too (D-CAP-6). The entry nearest to the deployment counts, and the box is nearer than its
// candies. It reads the bodies as linking leaves them, so a node that is being validated has its secrets too.
func (l *projectLink) secretFile(n *linkedNode, name spec.Name) spec.HostPath {
	if src := secretsOf(*n.Resolved)[name]; src != "" {
		return src
	}
	for _, s := range slices.Backward(l.stacks[n]) {
		if src := secretsOf(*s.Resolved)[name]; src != "" {
			return src
		}
	}
	return ""
}

// readSecretFrom reads a secret from the selected secret driver.
func readSecretFrom(ctx context.Context, driver provider, name spec.Name) (spec.Base64, error) {
	payload, err := json.Marshal(spec.SecretKey{Name: name})
	if err != nil {
		return "", err
	}
	reply, err := callProvider(ctx, driver, "read", "", payload)
	if err != nil {
		return "", err
	}
	var value spec.SecretValue
	err = json.Unmarshal(reply, &value)
	return value.Value, err
}

// hostProject is the local document alone: what the host selects and sets stands in it, inside a project too (D-PLUG-5).
func hostProject(ctx context.Context) (*projectRegistry, error) {
	local, err := localDocument()
	if err != nil {
		return nil, err
	}
	return openProject("", local, builtinPlugins, gitRepoSource(ctx), fetchProject(ctx))
}

// driverOf is the driver the host selects for a subsystem, running.
func driverOf(ctx context.Context, subsystem string) (provider, error) {
	p, word, err := selectedPlugin(ctx, subsystem)
	if err != nil {
		return provider{}, err
	}
	return providerIn(ctx, p, "driver", word)
}

// selectedPlugin is the plugin of the driver the host selects for a subsystem, as the local document resolves it, and
// the driver's word (D-DRV-1).
func selectedPlugin(ctx context.Context, subsystem string) (servingPlugin, string, error) {
	host, err := hostProject(ctx)
	if err != nil {
		return servingPlugin{}, "", err
	}
	word, err := host.selectedDriver(subsystem)
	if err != nil {
		return servingPlugin{}, "", err
	}
	p, err := pluginOfDriver(ctx, subsystem, word)
	return p, word, err
}

// pluginOfDriver is the plugin that serves the driver word of a subsystem on this host (D-DRV-1).
func pluginOfDriver(ctx context.Context, subsystem, word string) (servingPlugin, error) {
	host, err := hostProject(ctx)
	if err != nil {
		return servingPlugin{}, err
	}
	p, err := host.serving(spec.Key("driver:" + word))
	if err != nil {
		if errors.Is(err, errUnserved) {
			err = errors.New("is served by no built-in plugin and by none this document declares: declare its plugin here under `plugin:`, or, for what no driver has realized yet, select another driver")
		}
		return servingPlugin{}, callerror.Errorf("unmet", "%s: the %s driver %s %s", host.Scopes[0].Project.Key, subsystem, word, err)
	}
	return p, nil
}

// hostField is what the local document r was opened on writes in one field of the host, judged by the schema (D-DOC-1),
// nil when it writes none.
func (r *projectRegistry) hostField(name string) (*yaml.Node, error) {
	if err := r.parse(); err != nil {
		return nil, err
	}
	root := r.Scopes[0].Project
	for _, doc := range root.Docs {
		if value := doc.Directives[name]; value != nil {
			written := parsedDocument{File: doc.File, Directives: map[string]*yaml.Node{name: value}}
			if err := written.judge(root.kinds); err != nil {
				return nil, callerror.Errorf("invalid", "%s", err)
			}
			return value, nil
		}
	}
	return nil, nil
}

// selectedDriver is the driver the local document r was opened on selects for a subsystem, its default when
// the document selects none (D-DRV-1).
func (r *projectRegistry) selectedDriver(subsystem string) (string, error) {
	drivers, err := r.hostField("driver")
	if err != nil {
		return "", err
	}
	if word := field(drivers, subsystem); word != nil {
		return word.Value, nil
	}
	selected := cue.MakePath(cue.Str("driver").Optional(), cue.Str(subsystem))
	return r.Scopes[0].Project.kinds.document.LookupPath(selected).String()
}
