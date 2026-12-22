package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"cuelang.org/go/cue"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/hostenv"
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

// hostSecretRow answers `get secret`: a plugin reads the secrets its own candy lists (D-CAP-10), each from the
// host file its `use:` entry names, or else from the secret driver the local document selects (D-SEC-1).
func hostSecretRow(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error) {
	var h struct {
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(headerJSON, &h)
	if _, ok := hostCoreCallByID(h.CallID); !ok {
		return "", status.Error(codes.PermissionDenied, "denied: get secret: the call is not one core issued (D-PROTO-12)")
	}
	caller := hostCallerFrom(ctx)
	hostAuthMu.RLock()
	src, listed := hostCallerSecrets[caller][name]
	hostAuthMu.RUnlock()
	if !listed {
		return "", status.Errorf(codes.PermissionDenied, "denied: get secret %q: plugin %s does not list it under `need:` or `use:` (D-CAP-10)", name, hostCallerPluginName(caller))
	}
	if src == "" {
		return readSecret(ctx, name)
	}
	file := hostenv.ExpandHostHome(string(src))
	if !filepath.IsAbs(file) {
		return "", status.Errorf(codes.Internal, "secret %q: %s has no root on this host", name, src)
	}
	value, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", status.Errorf(codes.FailedPrecondition, "unmet: secret %q: this host has no %s", name, src)
	}
	if err != nil {
		return "", status.Errorf(codes.Unavailable, "secret %q: %v", name, err)
	}
	return spec.Base64(base64.StdEncoding.EncodeToString(value)), nil
}

// readSecret reads a secret from the selected secret driver. The host selects it, so its plugin is the one the
// local document resolves it to, inside a project too (D-DRV-1, D-PLUG-5).
func readSecret(ctx context.Context, name spec.Name) (spec.Base64, error) {
	local, err := localDocument()
	if err != nil {
		return "", err
	}
	host, err := openProject("", local, builtinPlugins, gitRepoSource, fetchProject)
	if err != nil {
		return "", err
	}
	driver, err := host.selectedDriver("secret")
	if err != nil {
		return "", err
	}
	key := spec.Key("driver:" + driver)
	p, err := host.serving(key)
	if err != nil {
		return "", status.Errorf(codes.FailedPrecondition, "unmet: secret %q: the secret driver %s %v", name, driver, err)
	}
	prov, err := providerIn(ctx, p, "driver", driver)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(spec.SecretKey{Name: name})
	if err != nil {
		return "", err
	}
	reply, err := callProvider(ctx, prov, "read", "", payload)
	if err != nil {
		return "", err
	}
	var value spec.SecretValue
	err = json.Unmarshal(reply, &value)
	return value.Value, err
}

// selectedDriver is the driver the local document r was opened on selects for a subsystem, its default when
// the document selects none (D-DRV-1).
func (r *projectRegistry) selectedDriver(subsystem string) (string, error) {
	r, err := r.parsed()
	if err != nil {
		return "", err
	}
	root := r.Scopes[0].Project
	drivers := root.kinds.document.LookupPath(cue.MakePath(cue.Str("driver").Optional()))
	for _, f := range root.Files {
		var document struct {
			Driver map[string]string `yaml:"driver"`
		}
		if err := yaml.Unmarshal(f.Data, &document); err != nil {
			return "", fmt.Errorf("%s: %w", f.Name, err)
		}
		for s, word := range document.Driver {
			drivers = drivers.FillPath(cue.MakePath(cue.Str(s)), word)
		}
	}
	return drivers.LookupPath(cue.MakePath(cue.Str(subsystem))).String()
}
