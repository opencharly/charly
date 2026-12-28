package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/literal"
	"cuelang.org/go/cue/parser"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/spec"
)

// apiMessages is what the apis of one plugin at one rev take and answer, as its own CUE module says (D-API-1). It is
// composed for the first call in a project of a command, and ends with that command.
type apiMessages struct {
	composed func() (*schemacompose.Instance, error)
}

// apiMessagesOf is that of the plugin p. provider names the plugin that serves an api for a caller (D-PLUG-8).
func apiMessagesOf(p servingPlugin, provider func(caller string, api spec.Key) (servingPlugin, error)) *apiMessages {
	return &apiMessages{composed: sync.OnceValues(func() (*schemacompose.Instance, error) {
		m := apiModules{trees: map[string]fs.FS{}, from: map[string]string{}, provider: provider}
		tree, module, _, err := wordPlugin{Label: p.Key, Tree: p.Tree}.moduleOf()
		if err != nil {
			return nil, fmt.Errorf("the schema of plugin %s: %w", p.Key, err)
		}
		if err := m.add(p, tree, module); err != nil {
			return nil, err
		}
		source, err := apiSource(module, p.Provide)
		if err != nil {
			return nil, err
		}
		composed, err := schemacompose.ComposeDocument(nil, source, m.trees)
		if err != nil {
			return nil, errors.Join(append([]error{err}, m.without...)...)
		}
		return composed, nil
	})}
}

// apiModules are the CUE modules the messages of an api are made of: its owner's, and each one they import from the
// owner of an api it calls (D-MOD-1).
type apiModules struct {
	trees    map[string]fs.FS
	from     map[string]string // the plugin each module is of
	provider func(caller string, api spec.Key) (servingPlugin, error)
	without  []error // why an api brought no module: a plugin can do without one (D-API-2), unless its messages import it
}

func (m *apiModules) add(p servingPlugin, tree fs.FS, name string) error {
	if other, ok := m.from[name]; ok {
		if other != p.Key {
			return fmt.Errorf("its messages import the CUE module %s from two plugins, %s and %s", name, other, p.Key)
		}
		return nil
	}
	m.trees[name], m.from[name] = tree, p.Key
	imported, err := importsOf(tree)
	if err != nil {
		return fmt.Errorf("the schema of plugin %s: %w", p.Key, err)
	}
	for _, api := range p.APIs {
		owner, err := m.provider(p.Key, spec.Key(string(ClassAPI)+":"+string(api)))
		if err != nil {
			m.without = append(m.without, fmt.Errorf("%s: the api %s: %w", p.Key, api, err))
			continue
		}
		tree, name, _, err := wordPlugin{Label: owner.Key, Tree: owner.Tree}.moduleOf()
		if err != nil {
			m.without = append(m.without, fmt.Errorf("the schema of plugin %s: %w", owner.Key, err))
			continue
		}
		if !imported[name+"/"+moduleSchemaDir] {
			continue
		}
		if err := m.add(owner, tree, name); err != nil {
			return err
		}
	}
	return nil
}

// importsOf are the packages that the schema of a module imports.
func importsOf(tree fs.FS) (map[string]bool, error) {
	files, err := fs.Glob(tree, moduleSchemaDir+"/*.cue")
	if err != nil {
		return nil, err
	}
	imported := map[string]bool{}
	for _, file := range files {
		source, err := fs.ReadFile(tree, file)
		if err != nil {
			return nil, err
		}
		parsed, err := parser.ParseFile(file, source, parser.ImportsOnly)
		if err != nil {
			return nil, err
		}
		for spec := range parsed.ImportSpecs() {
			target, err := literal.Unquote(spec.Path.Value)
			if err != nil {
				return nil, err
			}
			imported[ast.ParseImportPath(target).Path] = true
		}
	}
	return imported, nil
}

// placeholderShape is the start of a line of spec's placeholder file, up to the definition it stands for.
var placeholderShape = regexp.MustCompile(`(?m)^(#\w+:\s+)#`)

// apiSource is the CUE file that names the message table of each api among keys, from the package of module. It
// leaves the placeholders of spec (D-SCH-12) the shape spec gives them, because a message is no document.
func apiSource(module string, keys []spec.Key) (string, error) {
	placeholders, err := fs.ReadFile(schema.FS, "placeholder.cue")
	if err != nil {
		return "", err
	}
	var source strings.Builder
	fmt.Fprintf(&source, "package document\n\nimport (\n\t%q\n\towner %q\n)\n", specSchemaPackage, module+"/"+moduleSchemaDir)
	source.WriteString(placeholderShape.ReplaceAllString(strings.TrimPrefix(string(placeholders), "package schema\n"), "${1}schema.#"))
	for _, key := range keys {
		if role, api, _ := strings.Cut(string(key), ":"); role == string(ClassAPI) {
			table := apiTable(api)
			fmt.Fprintf(&source, "\n%s: owner.%s\n", table, table)
		}
	}
	return source.String(), nil
}

// specSchemaPackage is the package of the contract's own definitions.
const specSchemaPackage = "github.com/opencharly/spec/schema"

// apiTable is the name of the message table of an api, whose name may stand under a namespace (D-SCH-10).
func apiTable(api string) string {
	return definitionOf(api[strings.LastIndexByte(api, '.')+1:], "Api")
}

// The two messages of a method of an api, as `call` carries them and as the row of the method names them.
const (
	apiRequest = "request"
	apiReply   = "reply"
)

// check holds one message of the api of key to the row its method has in the owner's table, and gives the method.
// The message is `{<part>: {<method>: …}}`.
func (m *apiMessages) check(key spec.Key, part string, message []byte) (string, error) {
	_, api, _ := strings.Cut(string(key), ":")
	table := apiTable(api)
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(message, &envelope); err != nil {
		return "", callerror.Errorf("invalid", "%s: %s", table, err)
	}
	var tagged map[string]json.RawMessage
	if err := json.Unmarshal(envelope[part], &tagged); err != nil || len(tagged) != 1 {
		return "", callerror.Errorf("invalid", "%s: a %s has one key, the method it is of", table, part)
	}
	composed, err := m.composed()
	if err != nil {
		return "", callerror.Errorf("internal", "%s: %s", table, err)
	}
	for method, body := range tagged {
		row := cue.MakePath(cue.Def(table), cue.Str(method))
		if !composed.Value.LookupPath(row).Exists() {
			return "", callerror.Errorf("invalid", "%s: it has no method %q", table, method)
		}
		of := cue.MakePath(append(row.Selectors(), cue.Str(part))...).String()
		var held any
		if err := climodel.ReceiveJSON(composed.Ctx, composed.Value, of, body, &held); err != nil {
			return method, callerror.Errorf("invalid", "%s", err)
		}
		return method, nil
	}
	return "", nil
}

// checkReply is check for the reply to a request of method.
func (m *apiMessages) checkReply(key spec.Key, method string, message []byte) error {
	answered, err := m.check(key, apiReply, message)
	if err == nil && answered != method {
		_, api, _ := strings.Cut(string(key), ":")
		return callerror.Errorf("invalid", "%s: the reply is of %q and the request of %q", apiTable(api), answered, method)
	}
	return err
}
