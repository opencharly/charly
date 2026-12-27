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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

// unreadable refuses a secret the plugin caller neither lists nor made.
func unreadable(name spec.Name, caller string) error {
	return callerror.Errorf("denied", "get secret %q: plugin %s neither made it nor lists it under `need:` or `use:`, and it is of no display of a venue the call is given (D-ROLE-7)", name, caller)
}

// screensOf are the secrets of the displays of the venues that a request of core holds (D-ROLE-7): the one a check
// observes, and the one a deployment is realized in. A request that is no message never reaches its plugin.
func screensOf(request []byte) (secrets []spec.Name) {
	type venue struct {
		Display struct {
			Secret spec.Name `json:"secret"`
		} `json:"display"`
	}
	var in struct {
		Venue  venue `json:"venue"`
		Parent venue `json:"parent"`
	}
	if json.Unmarshal(request, &in) != nil {
		return nil
	}
	for _, at := range []venue{in.Venue, in.Parent} {
		if at.Display.Secret != "" {
			secrets = append(secrets, at.Display.Secret)
		}
	}
	return secrets
}

// hostSecretRow answers `get secret`: a plugin reads the secrets its own candy lists (D-CAP-10), each from the
// host file its `use:` entry names, or else from the secret driver the local document selects (D-SEC-1), a call
// that is given a venue the one of its display, and a call about a deployment of its own those its plugin made (D-ROLE-7).
func hostSecretRow(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error) {
	call, err := servedCall(ctx, "get secret", headerJSON)
	if err != nil {
		return "", err
	}
	ctx, end := call.within(ctx)
	defer end()
	caller := hostCallerFrom(ctx)
	hostAuthMu.RLock()
	src, listed := hostCallerSecrets[caller][name]
	hostAuthMu.RUnlock()
	listed = listed || slices.Contains(call.authority().Screens, name)
	if src == "" {
		if !listed {
			var refused *callerror.Error
			if err := call.permitSecret(); errors.As(err, &refused) && refused.Said.Code == "denied" {
				return "", unreadable(name, caller)
			} else if err != nil {
				return "", err
			}
		}
		driver, err := driverOf(ctx, secretStore)
		if err != nil {
			return "", fmt.Errorf("secret %q: %w", name, err)
		}
		if !listed {
			if maker, err := secretMaker(driver, name); err != nil {
				return "", err
			} else if maker != call.pluginRepo() {
				return "", unreadable(name, caller)
			}
		}
		return readSecretFrom(ctx, driver, name)
	}
	file, err := onHost(src)
	if err != nil {
		return "", fmt.Errorf("secret %q: %w", name, err)
	}
	value, err := os.ReadFile(string(file))
	if errors.Is(err, fs.ErrNotExist) {
		return "", status.Errorf(codes.FailedPrecondition, "unmet: secret %q: this host has no %s", name, src)
	}
	if err != nil {
		return "", status.Errorf(codes.Unavailable, "secret %q: %v", name, err)
	}
	return spec.Base64(base64.StdEncoding.EncodeToString(value)), nil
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
	p, err := host.serving(spec.Key("driver:" + word))
	if err != nil {
		if errors.Is(err, errUnserved) {
			err = errors.New("is served by no built-in plugin and by none this document declares: declare its plugin here under `plugin:`, or select another driver")
		}
		return servingPlugin{}, "", callerror.Errorf("unmet", "%s: the %s driver %s %s", host.Scopes[0].Project.Key, subsystem, word, err)
	}
	return p, word, nil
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
