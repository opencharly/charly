package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"cuelang.org/go/cue"
	cueyaml "cuelang.org/go/encoding/yaml"

	"github.com/opencharly/spec/spec"
)

// systemConfigEnv overrides the path of the system configuration (tests, alternate roots); it
// defaults to the file a native package installs (D-PLUG-5).
const systemConfigEnv = "CHARLY_SYSTEM_CONFIG"

// defaultSystemConfig is the system configuration a native package installs.
const defaultSystemConfig = "/etc/charly/charly.yml"

func systemConfigPath() string {
	if path := os.Getenv(systemConfigEnv); path != "" {
		return path
	}
	return defaultSystemConfig
}

// systemPluginRoots reads the `plugin:` declarations of the system configuration, which the project's
// configuration stack can never replace (D-PLUG-5): the roots of the plugin closure that the package
// installs. The set is checked against #PluginSet of the composed spec schema, so a declaration the
// schema refuses is an error naming the file; an absent file or an absent `plugin:` is an empty set.
func systemPluginRoots() (map[string]spec.PluginRef, error) {
	path := systemConfigPath()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]spec.PluginRef{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read system plugin roots %s: %w", path, err)
	}
	file, err := cueyaml.Extract(path, raw)
	if err != nil {
		return nil, fmt.Errorf("read system plugin roots %s: %w", path, err)
	}
	doc := cueSchemaCtx().BuildFile(file)
	if err := doc.Err(); err != nil {
		return nil, fmt.Errorf("read system plugin roots %s: %w", path, err)
	}
	roots := doc.LookupPath(cue.ParsePath("plugin"))
	if !roots.Exists() {
		return map[string]spec.PluginRef{}, nil
	}
	shape := sharedCueSchema().LookupPath(cue.ParsePath("#PluginSet"))
	if err := shape.Err(); err != nil {
		return nil, fmt.Errorf("the #PluginSet schema: %w", err)
	}
	checked := shape.Unify(roots)
	if err := checked.Validate(cue.Concrete(true)); err != nil {
		return nil, fmt.Errorf("%s: plugin: %w", path, err)
	}
	out := make(map[string]spec.PluginRef)
	if err := checked.Decode(&out); err != nil {
		return nil, fmt.Errorf("%s: plugin: %w", path, err)
	}
	return out, nil
}
