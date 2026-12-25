package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// hostConfigRow answers `get` of `config`: the section of the local document that is the calling plugin's own
// (D-STORE-2), judged and filled by the definition its module gives it (D-SCH-10). Without a definition the plugin
// takes none.
func hostConfigRow(ctx context.Context, headerJSON []byte) (spec.Opaque, error) {
	call, err := servedCall(ctx, "get config", headerJSON)
	if err != nil {
		return nil, err
	}
	if err := call.permit("config", spec.StorePermits["config"], ""); err != nil {
		return nil, err
	}
	word := pluginWord(call.pluginRepo())
	written, err := writtenSection(word)
	if err != nil {
		return nil, err
	}
	hostAuthMu.RLock()
	plugin := wordPlugin{Label: call.Caller, Tree: hostCallerTree[call.Caller]}
	hostAuthMu.RUnlock()
	schema, err := plugin.sectionSchema(string(word))
	if err != nil {
		return nil, fmt.Errorf("section %s: %w", word, err)
	}
	if !schema.Exists() {
		if written != nil {
			return nil, callerror.Errorf("invalid", "section.%s: plugin %s takes no section", word, call.Caller)
		}
		return nil, nil
	}
	if written == nil {
		written = spec.Opaque{}
	}
	value := schema.Unify(cuecontext.New().Encode(written))
	if err := value.Validate(cue.Concrete(true)); err != nil {
		return nil, callerror.Errorf("invalid", "section.%s: %s", word, err)
	}
	filled, err := value.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var section spec.Opaque
	return section, json.Unmarshal(filled, &section)
}

// writtenSection is what the local document writes for the plugin with this word, nil when it writes nothing.
func writtenSection(word spec.Name) (spec.Opaque, error) {
	host, err := hostProject()
	if err != nil {
		return nil, err
	}
	if err := host.parse(); err != nil {
		return nil, err
	}
	for _, f := range host.Scopes[0].Project.Files {
		var document struct {
			Section map[spec.Name]spec.Opaque `yaml:"section"`
		}
		if err := yaml.Unmarshal(f.Data, &document); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if section := document.Section[word]; section != nil {
			return section, nil
		}
	}
	return nil, nil
}

// sectionSchema is the definition of the plugin's section, which does not exist when its module has none.
func (p wordPlugin) sectionSchema(word string) (cue.Value, error) {
	tree, _, defined, err := p.moduleOf()
	name := definitionOf(word, "Section")
	if errors.Is(err, errNoModule) || err == nil && !defined[name] {
		return cue.Value{}, nil
	}
	if err != nil {
		return cue.Value{}, err
	}
	schema, err := schemacompose.ServedSchema(cuecontext.New(), tree, moduleSchemaDir)
	return schema.LookupPath(cue.ParsePath(name)), err
}
