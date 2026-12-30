package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"go.yaml.in/yaml/v4"
)

// defaultKind is the entry of the node table a mapping without a kind word belongs to (D-KIND-1). It is
// never written as a key.
const defaultKind = "candy"

// kindRow is what the composed document schema says of one kind: the fields its body declares, and the
// kinds that may stand inside the body and beside it (D-NEST-2).
type kindRow struct {
	Fields        map[string]bool
	Admit, Beside []string
	Drive         []string                             // the inner kinds its own driver drives (D-DRV-1)
	host          map[string]map[string]map[string]any // what a node of it needs of the machine it is written in (D-NEST-7)
	Deployment    bool                                 // it has a row in the table of the deployment kinds
	ungranted     bool                                 // its subsystem lists no `grant`, so nothing is granted to it (D-VAL-31)
	OnlyInner     bool                                 // it never stands at the top or beside another node (D-NEST-6)
	Applies       bool                                 // at the top it only connects, so an inner one applies to the node around it (D-NEST-6)
	forms         []cue.Value                          // the body's alternatives
	inner         []cue.Value                          // those of a node written inside another, which may differ (D-NEST-6)
}

// formsWith returns the forms of a body with what it writes in them: a schema may declare a field only beside
// another, as a candy does the fields of a box beside `from` (D-CANDY-1). A form that refuses a written word is
// left out; when every form refuses one, the word is returned as the one at fault.
func (r kindRow) formsWith(body *yaml.Node) (forms []cue.Value, at *yaml.Node, err error) {
	for _, form := range r.forms {
		key, refusal := fillWritten(&form, body)
		if refusal != nil {
			at, err = key, refusal
			continue
		}
		forms = append(forms, form)
	}
	if len(forms) > 0 {
		return forms, nil, nil
	}
	return r.forms, at, err
}

// fillWritten puts the written scalars of a form's fields in the form, and stops at the one it refuses.
func fillWritten(form *cue.Value, body *yaml.Node) (*yaml.Node, error) {
	declared, err := declaredFields(*form)
	if err != nil {
		return body, err
	}
	for key, value := range entries(body) {
		var word any
		if _, ok := declared[key.Value]; !ok || value.Kind != yaml.ScalarNode || value.Decode(&word) != nil || word == nil {
			continue
		}
		path := cue.MakePath(cue.Str(key.Value))
		*form = form.FillPath(path, word)
		if err := form.LookupPath(path).Err(); err != nil {
			return key, err
		}
	}
	return nil, nil
}

// kindTable is what the parser knows of the scope's schema (D-LOAD-2). It is read from the composed
// schema, so core holds no kind word and no nesting table.
type kindTable struct {
	ctx         *cue.Context // of the schema
	Kinds       map[string]kindRow
	Directives  map[string]bool
	checkField  map[string]cue.Value // the fields every check has
	verbs       map[string]cue.Value // what each verb checks
	driverTypes map[string]bool      // the capability types whose keys are drivers
	driverForms map[string][]string  // the forms the row of each driver declares (D-FORM-3)
	typeRefs    map[string][]string  // the kinds the keys of a capability type name (DESIGN pattern S9, a reference field)
	provided    map[string]bool      // the capability types a node, a plugin or a pipeline provides
	bound       map[string]bool      // those that bind when a deployment is realized
	applied     map[string]bool      // of these, those a driver applies (D-CAP-9)
	drivers     map[string]driverRow // by the word of each
	steps       map[string]cue.Value // each step but a check, by its intent
	document    cue.Value            // #Document
	innerName   cue.Value            // of a candy inside a candy
	repository  cue.Value            // #RepositoryRef
	name        cue.Value            // of anything
	deployField map[string]bool      // the fields of every deployment kind, which name no node inside or beside one
	digest      [sha256.Size]byte    // of the schema
}

// driverRow is what core reads of a row of the schema's table of drivers.
type driverRow struct {
	Bind         []string // the capability types it applies, and
	NetworkShare []string `json:"network_share"` // the subsystems whose networks it shares (D-CAP-9)
}

// documentNode is one node of a parsed document. Body holds the fields of the node's own kind; the nodes
// written inside and beside it are taken out of it.
type documentNode struct {
	Name, Kind    string
	File          string
	Line          int
	Key           *yaml.Node // its name as written
	Body          *yaml.Node
	Inner, Beside []*documentNode
	forms         []cue.Value // the alternatives of its body, with the fields that what it writes adds
}

// parsedDocument is one document as its author wrote it, sorted into directives and nodes.
type parsedDocument struct {
	File       string
	Source     []byte
	Directives map[string]*yaml.Node
	Nodes      []*documentNode
	Err        error // why the document is refused, beside what could be read of it
}

// documentParser sorts the keys of one document. It goes on after an error, so an author sees each one.
type documentParser struct {
	table kindTable
	file  string
	errs  []error
}

// onlyDocument reads the first document in data. A second one is an error.
func onlyDocument(data []byte) (tree yaml.Node, err error) {
	from := yaml.NewDecoder(bytes.NewReader(data))
	if err := from.Decode(&tree); err != nil && !errors.Is(err, io.EOF) {
		return tree, err
	}
	var second yaml.Node
	if err := from.Decode(&second); err == nil {
		return tree, fmt.Errorf("line %d: a second document begins, and a file is one", second.Line)
	} else if !errors.Is(err, io.EOF) {
		return tree, err
	}
	return tree, nil
}

// readYAML reads the one document in data. Whoever walks it follows its aliases, so one whose value contains itself, or
// that is made of aliases of aliases, is refused. So is a second document: a file is one, and each name in it stands once.
func readYAML(file string, data []byte) (yaml.Node, error) {
	tree, err := onlyDocument(data)
	if err != nil {
		return tree, fmt.Errorf("%s: %w", file, err)
	}
	if hasAlias(&tree) {
		var all any
		if err := tree.Load(&all, yaml.WithUniqueKeys(false)); err != nil {
			return tree, fmt.Errorf("%s: %w", file, err)
		}
		placeKeys(&tree)
	}
	return tree, nil
}

// placeKeys writes each key that is an alias as what it names, where the alias stands. So a key is one node to
// everybody who reads the document.
func placeKeys(n *yaml.Node) {
	for i, at := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && at.Kind == yaml.AliasNode {
			placed := *resolved(at)
			placed.Line, placed.Column, placed.Anchor, placed.Style = at.Line, at.Column, "", 0
			n.Content[i] = &placed
		}
		placeKeys(n.Content[i])
	}
}

func hasAlias(n *yaml.Node) bool {
	return n.Kind == yaml.AliasNode || slices.ContainsFunc(n.Content, hasAlias)
}

// parseDocument reads one document. Only the root document of a project writes directives.
func (t kindTable) parseDocument(file string, data []byte, root bool) (*parsedDocument, error) {
	tree, err := readYAML(file, data)
	if err != nil {
		return nil, err
	}
	doc := &parsedDocument{File: file, Source: data, Directives: map[string]*yaml.Node{}}
	if len(tree.Content) == 0 {
		return doc, nil
	}
	p := &documentParser{table: t, file: file}
	top := resolved(tree.Content[0])
	if top.Kind != yaml.MappingNode {
		return nil, p.at(top, "a document is a mapping of names to nodes")
	}
	for key, value := range p.pairs(top) {
		switch {
		case t.Directives[key.Value] && !root:
			p.fail(key, "%q is a directive, and only the root document of a project writes one", key.Value)
		case t.Directives[key.Value]:
			doc.Directives[key.Value] = value
		case value.Kind != yaml.MappingNode:
			p.fail(key, "%q is no directive, and a node is a mapping%s", key.Value, nearest(key.Value, t.Directives))
		default:
			doc.Nodes = append(doc.Nodes, p.node(key, value))
		}
	}
	return doc, errors.Join(p.errs...)
}

// node reads a mapping by its kind key (D-LOAD-5). Every other key beside a kind key names a node that
// stands beside this one.
func (p *documentParser) node(name, value *yaml.Node) *documentNode {
	n := &documentNode{Name: name.Value, Kind: defaultKind, File: p.file, Line: name.Line, Key: name, Body: value}
	words := p.kindWords(value)
	if len(words) > 1 {
		p.fail(name, "node %q: exactly one of: %s", name.Value, strings.Join(words, ", "))
		return n
	}
	if len(words) == 1 {
		n.Kind = words[0]
		for key, v := range p.pairs(value) {
			if key.Value == n.Kind {
				n.Body = v
			} else if beside := p.admitted(n, key, v, p.table.Kinds[n.Kind].Beside, "beside"); beside != nil {
				n.Beside = append(n.Beside, beside)
			}
		}
	}
	if n.Body.Kind != yaml.MappingNode {
		p.fail(name, "node %q: the body of %s is a mapping", name.Value, n.Kind)
		return n
	}
	row, body := p.table.Kinds[n.Kind], *n.Body
	forms, at, err := row.formsWith(n.Body)
	fields := maps.Clone(row.Fields)
	for _, form := range forms {
		declared, _ := declaredFields(form)
		for word := range declared {
			fields[word] = true
		}
	}
	if err != nil && slices.ContainsFunc(p.keys(n.Body), func(word string) bool { return !row.Fields[word] }) {
		p.fail(at, "node %q: %s: %v", name.Value, at.Value, err)
		return n
	}
	n.forms = forms
	body.Content = nil
	for key, v := range p.pairs(n.Body) {
		if fields[key.Value] {
			body.Content = append(body.Content, key, v)
		} else if inner := p.admitted(n, key, v, row.Admit, "inside"); inner != nil {
			n.Inner = append(n.Inner, inner)
		}
	}
	n.Body = &body
	return n
}

// admitted reads a key that is no field of its parent as a node the parent's row admits there. A mapping
// without a kind word is a node only where a candy may stand.
func (p *documentParser) admitted(parent *documentNode, key, value *yaml.Node, admit []string, where string) *documentNode {
	if value.Kind != yaml.MappingNode || len(admit) == 0 ||
		len(p.kindWords(value)) == 0 && !slices.Contains(admit, defaultKind) {
		p.fail(key, "node %q: %q is no field of the kind %s%s", parent.Name, key.Value, parent.Kind, nearest(key.Value, p.table.Kinds[parent.Kind].Fields))
		return nil
	}
	n := p.node(key, value)
	if !slices.Contains(admit, n.Kind) {
		p.fail(key, "node %q: a %s cannot stand %s a %s, which admits %s", key.Value, n.Kind, where, parent.Kind, strings.Join(admit, ", "))
	}
	return n
}

// kindWords returns the kind words a mapping writes, in its order.
func (p *documentParser) kindWords(value *yaml.Node) []string {
	return slices.DeleteFunc(p.keys(value), func(word string) bool {
		_, ok := p.table.Kinds[word]
		return !ok || word == defaultKind
	})
}

// keys returns the distinct keys of a mapping, in its order.
func (p *documentParser) keys(value *yaml.Node) []string {
	var words []string
	for key := range entries(value) {
		if !slices.Contains(words, key.Value) {
			words = append(words, key.Value)
		}
	}
	return words
}

// pairs yields each key of a mapping with its value. A key written twice, and one that is no word, is an
// error at its line.
func (p *documentParser) pairs(m *yaml.Node) iter.Seq2[*yaml.Node, *yaml.Node] {
	return func(yield func(key, value *yaml.Node) bool) {
		lines := map[string]int{}
		for key, value := range entries(m) {
			if key.Kind != yaml.ScalarNode {
				p.fail(key, "a key is one word")
				continue
			}
			if line, ok := lines[key.Value]; ok {
				p.fail(key, "%q is already written at line %d", key.Value, line)
				continue
			}
			lines[key.Value] = key.Line
			if !yield(key, value) {
				return
			}
		}
	}
}

// entries yields each key of a mapping with its value, as they are written.
func entries(m *yaml.Node) iter.Seq2[*yaml.Node, *yaml.Node] {
	return func(yield func(key, value *yaml.Node) bool) {
		for i := 0; m.Kind == yaml.MappingNode && i+1 < len(m.Content); i += 2 {
			if !yield(m.Content[i], resolved(m.Content[i+1])) {
				return
			}
		}
	}
}

func (p *documentParser) at(n *yaml.Node, format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", p.file, n.Line, fmt.Sprintf(format, args...))
}

func (p *documentParser) fail(n *yaml.Node, format string, args ...any) {
	p.errs = append(p.errs, p.at(n, format, args...))
}

// resolved follows an alias to the value it names.
func resolved(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// nearest names the declared word closest to the one written, or nothing when none is close.
func nearest(word string, declared map[string]bool) string {
	best, at := "", len(word)/2+1
	for _, d := range slices.Sorted(maps.Keys(declared)) {
		if n := editDistance(word, d); n < at {
			best, at = d, n
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf("; the nearest is %q", best)
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := range len(a) {
		cur := append(make([]int, 0, len(b)+1), i+1)
		for j := range len(b) {
			change := prev[j]
			if a[i] != b[j] {
				change++
			}
			cur = append(cur, min(change, prev[j+1]+1, cur[j]+1))
		}
		prev = cur
	}
	return prev[len(b)]
}

// fieldOfRows is the list of words in one field of each row of a table, for the rows that have the field.
func fieldOfRows(rows map[string]cue.Value, name string) (map[string][]string, error) {
	out := map[string][]string{}
	for word, row := range rows {
		value := row.LookupPath(cue.ParsePath(name))
		if !value.Exists() {
			continue
		}
		var words []string
		if err := value.Decode(&words); err != nil {
			return nil, fmt.Errorf("document schema: %s of %s: %w", name, word, err)
		}
		out[word] = words
	}
	return out, nil
}

// kindTableOf reads the table from the composed document schema: the directives of #Document, the kinds
// of #NodeAlt and of the inner nodes, and what each deployment kind's row admits.
func kindTableOf(ctx *cue.Context, document cue.Value, pkg string) (kindTable, error) {
	t := kindTable{ctx: ctx, Kinds: map[string]kindRow{}, Directives: map[string]bool{}}
	read := func(p cue.Path) (map[string]cue.Value, error) {
		table := document.LookupPath(p)
		if !table.Exists() {
			return nil, fmt.Errorf("document schema: it has no %s", p)
		}
		out, err := declaredFields(table)
		if err != nil {
			return nil, fmt.Errorf("document schema: %s: %w", p, err)
		}
		return out, nil
	}
	directives, err := read(cue.ParsePath("#Document"))
	if err != nil {
		return t, err
	}
	for word := range directives {
		t.Directives[word] = true
	}
	t.document = document.LookupPath(cue.ParsePath("#Document"))
	t.innerName = document.LookupPath(cue.ParsePath("#InnerCandyName"))
	t.repository = document.LookupPath(cue.ParsePath("#RepositoryRef"))
	t.name, t.deployField = document.LookupPath(cue.ParsePath("#Name")), map[string]bool{}
	if t.checkField, err = read(cue.MakePath(cue.Hid("_checkField", pkg))); err != nil {
		return t, err
	}
	if t.verbs, err = read(cue.MakePath(cue.Hid("_verb", pkg))); err != nil {
		return t, err
	}
	if t.steps, err = read(cue.MakePath(cue.Hid("_stepAlt", pkg))); err != nil {
		return t, err
	}
	delete(t.steps, checkIntent)
	drivers, err := read(cue.MakePath(cue.Hid("_driverRow", pkg)))
	if err != nil {
		return t, err
	}
	if t.driverForms, err = fieldOfRows(drivers, "form"); err != nil {
		return t, err
	}
	types, err := read(cue.MakePath(cue.Hid("_capabilityType", pkg)))
	if err != nil {
		return t, err
	}
	if err := rowsOf(read, "_boundType", pkg, &t.applied); err != nil {
		return t, err
	}
	if err := rowsOf(read, "_driverRow", pkg, &t.drivers); err != nil {
		return t, err
	}
	t.driverTypes = map[string]bool{}
	t.provided, t.bound = map[string]bool{}, map[string]bool{}
	for word, row := range types {
		_, t.bound[word] = t.applied[word]
		t.provided[word] = row.LookupPath(cue.ParsePath("provide")).Exists()
		if refersTo(row.LookupPath(cue.ParsePath("key")), "#DriverWord") {
			t.driverTypes[word] = true
		}
	}
	if t.typeRefs, err = fieldOfRows(types, "ref"); err != nil {
		return t, err
	}
	kinds, err := read(cue.ParsePath("#NodeAlt"))
	if err != nil {
		return t, err
	}
	inner, err := read(cue.MakePath(cue.Hid("_#InnerNode", pkg)))
	if err != nil {
		return t, err
	}
	rows, err := read(cue.MakePath(cue.Hid("_deploymentKind", pkg)))
	if err != nil {
		return t, err
	}
	need := document.LookupPath(cue.ParsePath("#Need"))
	innerForms := map[string][]cue.Value{}
	onlyInner := map[string]bool{}
	for word, node := range inner {
		if _, ok := kinds[word]; !ok {
			kinds[word], onlyInner[word] = node, true
		}
		if innerForms[word], err = keyedForms(word, node); err != nil {
			return t, err
		}
	}
	for word, node := range kinds {
		row := kindRow{Fields: map[string]bool{}, inner: innerForms[word], OnlyInner: onlyInner[word]}
		if word == defaultKind {
			row.Admit = []string{defaultKind}
		}
		if row.forms, err = keyedForms(word, node); err != nil {
			return t, err
		}
		for _, form := range row.forms {
			declared, err := declaredFields(form)
			if err != nil {
				return t, fmt.Errorf("document schema: kind %s: %w", word, err)
			}
			for field := range declared {
				row.Fields[field] = true
			}
		}
		if declared, ok := rows[word]; ok {
			if err := row.deploys(declared, need, document.LookupPath(cue.MakePath(cue.Hid("_subsystem", pkg), cue.Str(word), cue.Str("method")))); err != nil {
				return t, fmt.Errorf("document schema: kind %s: %w", word, err)
			}
			maps.Copy(t.deployField, row.Fields)
		}
		t.Kinds[word] = row
	}
	return t, nil
}

// deploys reads the row of a deployment kind, and the methods its subsystem has.
func (r *kindRow) deploys(declared, need, methods cue.Value) error {
	var nesting struct {
		Admit, Beside, Drive, Top []string
	}
	if err := declared.Decode(&nesting); err != nil {
		return err
	}
	r.Admit, r.Beside, r.Drive, r.Deployment = nesting.Admit, nesting.Beside, nesting.Drive, true
	r.Applies = slices.Equal(nesting.Top, []string{"connect"})
	if host := declared.LookupPath(cue.ParsePath("host")); host.Exists() {
		if err := host.Unify(need).Decode(&r.host); err != nil {
			return fmt.Errorf("its host: %w", err)
		}
	}
	if methods.Exists() { // a kind of another plugin has no row there
		var lifecycle []string
		if err := methods.Decode(&lifecycle); err != nil {
			return fmt.Errorf("its subsystem: %w", err)
		}
		r.ungranted = !slices.Contains(lifecycle, "grant")
	}
	return nil
}

// keyedForms are the alternatives of the body a node of a kind has under its kind word; the candy's is the
// node itself.
func keyedForms(word string, node cue.Value) ([]cue.Value, error) {
	body := node
	if word != defaultKind {
		keyed, err := declaredFields(node)
		if err != nil {
			return nil, fmt.Errorf("document schema: kind %s: %w", word, err)
		}
		body = keyed[word]
	}
	forms, err := bodyForms(body)
	if err != nil {
		return nil, fmt.Errorf("document schema: kind %s: %w", word, err)
	}
	return forms, nil
}

func declaredFields(v cue.Value) (map[string]cue.Value, error) {
	it, err := v.Fields(cue.Optional(true))
	if err != nil {
		return nil, err
	}
	out := map[string]cue.Value{}
	for it.Next() {
		out[it.Selector().Unquoted()] = it.Value()
	}
	return out, nil
}

// bodyForms returns the alternatives of a body, or the body itself when it has one form.
func bodyForms(v cue.Value) ([]cue.Value, error) {
	_, err := declaredFields(v)
	// The fields of a disjunction with a default are those of the default alone.
	if _, defaulted := v.Default(); err == nil && !defaulted {
		return []cue.Value{v}, nil
	}
	if d := cue.Dereference(v); d.Path().String() != v.Path().String() {
		return bodyForms(d)
	}
	op, args := v.Expr()
	if op != cue.OrOp && op != cue.AndOp {
		op, args = v.Eval().Expr()
	}
	if op != cue.OrOp && op != cue.AndOp {
		if err != nil {
			return nil, err
		}
		return []cue.Value{v}, nil
	}
	var forms []cue.Value
	for _, arg := range args {
		of, err := bodyForms(arg)
		if err != nil {
			return nil, err
		}
		forms = append(forms, of...)
	}
	return forms, nil
}

// rowsOf reads a table of the schema into rows, by the word of each.
func rowsOf[T any](read func(cue.Path) (map[string]cue.Value, error), table, pkg string, rows *map[string]T) error {
	values, err := read(cue.MakePath(cue.Hid(table, pkg)))
	if err != nil {
		return err
	}
	*rows = map[string]T{}
	for word, value := range values {
		var row T
		if err := value.Decode(&row); err != nil {
			return fmt.Errorf("document schema: %s: %s: %w", table, word, err)
		}
		(*rows)[word] = row
	}
	return nil
}
