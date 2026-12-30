package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/parser"
	"cuelang.org/go/mod/modfile"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/spec"
)

// wordPlugin is one plugin a resolution scope's words resolve to: the tree of its rev, and its keys as
// the documents of the scope write them.
type wordPlugin struct {
	Label string // names the plugin in an error
	Tree  fs.FS
	Keys  []spec.Key
}

// documentSchema is the composed document schema of one resolution scope, and what the parser reads
// from it.
type documentSchema struct {
	Instance *schemacompose.Instance
	Kinds    kindTable
}

// moduleFile and moduleSchemaDir are where a CUE module declares itself and where its package stands.
const (
	moduleFile      = "cue.mod/module.cue"
	moduleSchemaDir = "schema"
)

// composeDocumentSchema builds the document schema of a scope from spec and the CUE module of each
// plugin its words resolve to (DESIGN's heading "Composition at runtime").
func composeDocumentSchema(plugins []wordPlugin) (*documentSchema, error) {
	source, modules, err := documentSource(plugins)
	if err != nil {
		return nil, err
	}
	return documentSchemas.of(source, modules, func(digest [sha256.Size]byte) (*documentSchema, error) {
		instance, err := schemacompose.ComposeDocument(nil, source, modules)
		if err != nil {
			return nil, err
		}
		kinds, err := kindTableOf(instance.Ctx, instance.Value, instance.Build.ID())
		if err != nil {
			return nil, err
		}
		if _, err := commandDefinitions(instance.Value, instance.Build.ID()); err != nil {
			return nil, err
		}
		kinds.digest = digest
		return &documentSchema{Instance: instance, Kinds: kinds}, nil
	})
}

// composedOnce keeps what the process has composed from CUE, by the digest of that CUE. To compose takes long, a
// process asks for the same again and again, and what comes out is only read: CUE's values are immutable and for
// concurrent use.
type composedOnce[T any] struct{ made sync.Map }

var (
	documentSchemas composedOnce[*documentSchema]
	candyFieldNames composedOnce[[]string]
)

// of composes from source and the CUE of modules, if the process has not yet. Who asks meanwhile waits for the result.
func (c *composedOnce[T]) of(source string, modules map[string]fs.FS, compose func(digest [sha256.Size]byte) (T, error)) (T, error) {
	digest, err := schemaDigest(source, modules)
	if err != nil {
		var none T
		return none, err
	}
	made, _ := c.made.LoadOrStore(digest, sync.OnceValues(func() (T, error) { return compose(digest) }))
	return made.(func() (T, error))()
}

// schemaDigest names a document schema by core's part of it and the CUE of every plugin.
func schemaDigest(source string, modules map[string]fs.FS) (digest [sha256.Size]byte, err error) {
	h := sha256.New()
	fmt.Fprintf(h, "%q", source)
	for _, name := range slices.Sorted(maps.Keys(modules)) {
		files, err := fs.Glob(modules[name], moduleSchemaDir+"/*.cue")
		if err != nil {
			return digest, err
		}
		for _, file := range append(files, moduleFile) {
			data, err := fs.ReadFile(modules[name], file)
			if err != nil {
				return digest, err
			}
			fmt.Fprintf(h, "%q %q %q", name, file, data)
		}
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}

var errNoModule = errors.New("it holds no CUE module")

// moduleOf finds the CUE module of a plugin's tree and reads the path it declares and the names its
// schema defines.
func (p wordPlugin) moduleOf() (tree fs.FS, name string, defined map[string]bool, err error) {
	at := ""
	err = fs.WalkDir(p.Tree, ".", func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix("/"+file, "/"+moduleFile) {
			return err
		}
		if at != "" {
			return fmt.Errorf("it holds two CUE modules, %s and %s", at, file)
		}
		at = file
		return nil
	})
	if err == nil && at == "" {
		err = errNoModule
	}
	if err != nil {
		return nil, "", nil, err
	}
	data, err := fs.ReadFile(p.Tree, at)
	if err != nil {
		return nil, "", nil, err
	}
	declared, err := modfile.ParseNonStrict(data, at)
	if err != nil {
		return nil, "", nil, err
	}
	if tree, err = fs.Sub(p.Tree, path.Dir(path.Dir(at))); err != nil {
		return nil, "", nil, err
	}
	files, err := fs.Glob(tree, moduleSchemaDir+"/*.cue")
	if err != nil {
		return nil, "", nil, err
	}
	defined = map[string]bool{}
	for _, file := range files {
		source, err := fs.ReadFile(tree, file)
		if err != nil {
			return nil, "", nil, err
		}
		parsed, err := parser.ParseFile(file, source)
		if err != nil {
			return nil, "", nil, err
		}
		for _, decl := range parsed.Decls {
			if field, ok := decl.(*ast.Field); ok {
				if label, _, err := ast.LabelName(field.Label); err == nil {
					defined[label] = true
				}
			}
		}
	}
	return tree, ast.ParseImportPath(declared.Module).Path, defined, nil
}

// definitionOf is the name of what a plugin defines for a word (D-SCH-10): `#`, each part of the word
// capitalized, and the suffix of the role.
func definitionOf(word, suffix string) string {
	name := "#"
	for part := range strings.FieldsFuncSeq(word, func(r rune) bool { return r == '_' || r == '-' }) {
		name += strings.ToUpper(part[:1]) + part[1:]
	}
	return name + suffix
}

// needsDefinition says whether the plugin of a key defines something for it: for every word and api but a driver
// of charly's own set, whose row is the contract's (D-DRV-1).
func needsDefinition(key spec.Key) bool {
	role, word, _ := strings.Cut(string(key), ":")
	return role != "driver" || strings.Contains(word, ".")
}

// documentRows are the rows core writes from a scope's registry, by the table they stand in.
type documentRows struct {
	kind, deploymentKind, verb, capability []string
	driver, driverRow, command             []string
	candy                                  string // the import that defines the candy
	candyField                             []string
}

// documentSource writes the CUE file core gives the document schema: the tag tables and the shapes of
// spec's placeholders, from the keys of the scope's plugins (D-PAT-2, D-SCH-12). A plugin without the
// definition of a word it serves is an error (D-SCH-10).
func documentSource(plugins []wordPlugin) (string, map[string]fs.FS, error) {
	var rows documentRows
	var imports []string
	var errs []error
	modules := map[string]fs.FS{}
	for i, p := range plugins {
		if !slices.ContainsFunc(p.Keys, needsDefinition) {
			for _, key := range p.Keys {
				_, err := rows.add(p, key, "", nil)
				errs = append(errs, err)
			}
			continue
		}
		tree, name, defined, err := p.moduleOf()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: its schema: %w", p.Label, err))
			continue
		}
		if _, ok := modules[name]; ok {
			errs = append(errs, fmt.Errorf("%s: another plugin of the scope declares the CUE module %s too", p.Label, name))
			continue
		}
		modules[name] = tree
		from := "_p" + strconv.Itoa(i)
		used := false
		for _, key := range p.Keys {
			uses, err := rows.add(p, key, from, defined)
			used = used || uses
			if key == candyKey && err == nil {
				rows.candyField, err = candyFields(tree)
			}
			errs = append(errs, err)
		}
		if used {
			imports = append(imports, fmt.Sprintf("\t%s %q\n", from, name+"/"+moduleSchemaDir))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return "", nil, err
	}
	if rows.candy == "" {
		return "", nil, errors.New("no plugin of the scope serves kind:candy")
	}
	return rows.source(imports), modules, nil
}

// candyKey is the registry key of the candy, whose document has no kind word.
const candyKey spec.Key = "kind:candy"

// candyFields are the fields a candy or a box has, from the definition in its plugin's tree. The name of an
// inner candy is none of them: as a field it would demand a candy as its value, and that one another, without end.
func candyFields(tree fs.FS) ([]string, error) {
	return candyFieldNames.of("", map[string]fs.FS{"": tree}, func([sha256.Size]byte) ([]string, error) {
		ctx := cuecontext.New()
		schema, err := schemacompose.ServedSchema(ctx, tree, moduleSchemaDir)
		if err != nil {
			return nil, err
		}
		box := schema.LookupPath(cue.ParsePath("#Candy")).Unify(ctx.CompileString(`{from: "a"}`))
		declared, err := declaredFields(box)
		if err != nil {
			return nil, fmt.Errorf("#Candy: %w", err)
		}
		return slices.Sorted(maps.Keys(declared)), nil
	})
}

// whole and spread are how a row takes a plugin's definition: a body as it is, and the row of a table
// spread into it, so that the table adds the fields the plugin leaves out (DESIGN pattern S6, a shared shape).
const (
	whole  = "%s"
	spread = "{%s...}"
)

// add writes the row of one registry key, and says whether it uses the plugin's package.
func (r *documentRows) add(p wordPlugin, key spec.Key, from string, defined map[string]bool) (bool, error) {
	role, name, _ := strings.Cut(string(key), ":")
	written := strconv.Quote(name)
	word := name[strings.LastIndexByte(name, '.')+1:] // a definition's name leaves the namespace out
	need := func(names ...string) error {
		for _, name := range names {
			if !defined[name] {
				return fmt.Errorf("%s: it serves %s, and its schema does not define %s", p.Label, key, name)
			}
		}
		return nil
	}
	row := func(table *[]string, form, name string) (bool, error) {
		*table = append(*table, fmt.Sprintf("\t%s: "+form+"\n", written, from+"."+name))
		return true, need(name)
	}
	switch {
	case key == candyKey:
		r.candy = from
		return true, need("#Candy", "#InnerCandy", "#ContentFields")
	case role == "kind" && defined[definitionOf(word, "Kind")]:
		return row(&r.deploymentKind, spread, definitionOf(word, "Kind"))
	case role == "kind":
		return row(&r.kind, whole, definitionOf(word, ""))
	case role == "verb":
		return row(&r.verb, whole, definitionOf(word, "Check"))
	case role == "type":
		return row(&r.capability, spread, definitionOf(word, "Type"))
	case role == "subcommand":
		return row(&r.command, whole, definitionOf(word, "Subcommand"))
	case role == "api":
		return false, need(definitionOf(word, "Api"))
	case role == "driver":
		r.driver = append(r.driver, written)
		if needsDefinition(key) {
			return row(&r.driverRow, spread, definitionOf(word, "Driver"))
		}
	}
	return false, nil
}

// quoted writes words as the elements of a CUE list.
func quoted(words []string) string {
	out := make([]string, len(words))
	for i, word := range words {
		out[i] = strconv.Quote(word)
	}
	return strings.Join(out, ", ")
}

// source is the CUE file with its rows in their tables.
func (r *documentRows) source(imports []string) string {
	for _, table := range [][]string{r.kind, r.deploymentKind, r.verb, r.capability, r.driver, r.driverRow, r.command} {
		slices.SortFunc(table, cmp.Compare[string])
	}
	check := ""
	if len(r.verb) > 0 {
		check = "\tcheck: {schema.#CheckFields..., or([for _, a in _verbAlt {a}])...}\n"
	}
	return strings.NewReplacer(
		"IMPORTS", strings.Join(imports, ""),
		"KINDS", strings.Join(r.kind, ""),
		"DEPLOYMENTS", strings.Join(r.deploymentKind, ""),
		"VERBS", strings.Join(r.verb, ""),
		"TYPES", strings.Join(r.capability, ""),
		"DRIVERS", strings.Join(r.driver, ", "),
		"DRIVERROWS", strings.Join(r.driverRow, ""),
		"COMMANDS", strings.Join(r.command, ""),
		"CHECK", check,
		"FIELDS", quoted(r.candyField),
		"CANDY", r.candy,
	).Replace(documentTemplate)
}

// documentTemplate is core's part of the document schema. A node is judged alone, by the alternative its
// kind key selects (D-LOAD-5), with the nodes inside and beside it taken out; so no body repeats which
// nodes it admits, which its row says.
const documentTemplate = `package document

import (
	"list"
	"strings"

	"github.com/opencharly/spec/schema"
IMPORTS)

// The kinds that are no deployment, and the row of each deployment kind.
_kind: {
KINDS}

// The definitions of the commands, and the two forms of one (D-CLI-8).
_command: {
COMMANDS}
_commandRow:   schema.#CommandRow
_commandTable: schema.#CommandTable

_deploymentKind: [string]: schema.#DeploymentKindRow
_deploymentKind: {
DEPLOYMENTS}

_#Body: {for k, r in _deploymentKind {(k): {
	schema.#DeploymentFields...
	if r.content {CANDY.#ContentFields...}
}}}
_#Placed: {for k, r in _deploymentKind {(k): {
	create: {_#Body[k]..., r.create...}
	if len(r.connect) > 0 {
		connect: {_#Body[k]..., connect!: or([for v in r.connect {schema.#VenueAlt[v]}]), if r.connect_create {r.create...}}
	}
}}}
_#TopBody: {for k, r in _deploymentKind if len(r.top) > 0 {(k): or([for p in r.top {_#Placed[k][p]}])}}

// A node of the project, by its kind.
#NodeAlt: {
	candy: CANDY.#Candy
	for k, body in _kind {(k): {(k)!: body}}
	for k, body in _#TopBody {(k): {(k)!: body}}
}
// A node inside another, which is created there (D-NEST-6).
_#InnerNode: {
	candy: CANDY.#InnerCandy
	for k, _ in _deploymentKind {(k): {(k)!: _#Placed[k].create}}
}

// The capability types: the rows of spec, and those of the plugins. @word says that the keys of a shape are
// words of that role, also where another shape spreads it.
_capabilityType: [string]: schema.#CapabilityRow
_capabilityType: {
	for t, r in schema._capability {(t): {r...}}
TYPES}
// Those that bind when a deployment is realized (D-CAP-4): the ones spec says so of, and each type of a plugin that a
// node provides. True is one that a driver applies (D-CAP-9). What else a node provides binds elsewhere: a role word in the registry, a parameter in a build.
_boundType: {
	for t, r in schema._bound {(t): r.applied}
	for t, r in _capabilityType if r.provide != _|_ && schema._capability[t] == _|_ {(t): false}
}
#Need: {@word(type), for t, c in _capabilityType if c.need != _|_ {
	(t)?: {[c.key]: {c.need..., if c.lease {schema.#LeaseFields...}}}
}}
#Use: {@word(type), for t, c in _capabilityType if c.use != _|_ {
	(t)?: {[c.key]: {c.use..., if c.lease {schema.#LeaseFields...}}}
}}
#Provide: {@word(type), for t, c in _capabilityType if c.provide != _|_ {(t)?: {[c.key]: c.provide}}}

// Each verb and what it checks. A fact verb observes an artifact as well as a deployment, any other a
// deployment alone (D-VERB-7).
_verb: {
VERBS}
_factVerb: {for w, _ in schema.#FactVerbAlt {(w): true}}
_verbAlt: {for w, input in _verb {(w): {
	(w)!: input
	if _factVerb[w] != _|_ {schema.#ArtifactPhase...}
	if _factVerb[w] == _|_ {schema.#DeploymentPhase...}
}}}
_checkField: {schema.#CheckFields..., schema.#ArtifactPhase...}
_stepAlt: {
	run:           schema.#StepAlt.run
CHECK	harness_check: schema.#StepAlt.harness_check
	harness_run:   schema.#StepAlt.harness_run
}
#Step: or([for _, a in _stepAlt {a}])
_deploymentStepAlt: {
	for intent, a in _stepAlt if intent != "check" {(intent): a}
	if _stepAlt.check != _|_ {check: {_stepAlt.check..., schema.#DeploymentPhase...}}
}
#DeploymentStep: or([for _, a in _deploymentStepAlt {a}])
_labelStepAlt: {for intent, a in _stepAlt if schema.#LabelStepAlt[intent] != _|_ {(intent): a}}
#LabelStep: or([for _, a in _labelStepAlt {a}])

// The driver table: the rows of spec, and those of the plugins (D-DRV-1).
_driverRow: {
	for w, r in schema._driver {(w): r}
DRIVERROWS}
_scopeDriver:   [DRIVERS]
#DriverWord:     or(schema._driverWord) | or(_scopeDriver)
#PackageManager: or(schema._packageManagerWord)
_buildManagerWord: [for w, r in schema._manager if r.time == "build" {w}]
#BuildManager:   or(_buildManagerWord)
_candyField:     [FIELDS]
_kindWord: [for w, _ in _kind {w}]
_deploymentKindWord: [for w, _ in _deploymentKind {w}]
_reserved: strings.Join(list.Concat([_kindWord, _deploymentKindWord]), "|")
#InnerCandyName: schema.#Name & !~"^(\(strings.Join(_candyField, "|"))|\(_reserved))$"
`
