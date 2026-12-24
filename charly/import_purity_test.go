package main

// The import gate of core (D-MOD-1): core imports the standard library, spec, its own packages, the sdk packages
// that DESIGN gives to the host, and the reviewed third-party modules. It holds no alias of a spec declaration
// either: a caller names spec itself.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// allowedThirdPartyPrefixes is the reviewed, exact-module allowlist of non-
// opencharly external dependencies charly/ (the plugin HOST) may import. Each
// entry is a module-root; the import itself or any of its subpackages
// (module/...) is allowed. Derived from the CURRENT charly/ import set — every
// entry below is exercised by real production or test code, reviewed here, not
// invented.
var allowedThirdPartyPrefixes = []string{
	"cuelang.org/go",             // CUE ingress-schema validation (cue_*.go)
	"github.com/alecthomas/kong", // the Kong CLI grammar (main.go, image.go, …)
	"golang.org/x/term",          // terminal-detection (main.go)
	"google.golang.org/grpc",     // host service gRPC transport (internal/hostsvc)
	"go.yaml.in/yaml/v4",         // comment-preserving *yaml.Node edits (registry_bootstrap.go, tests)
}

// allowedOpencharlyPrefixes is the reviewed opencharly-module allowlist.
//   - github.com/opencharly/spec is the wire-type + Op-vocabulary contract every
//     host and plugin shares (the proto/plugin-api wire contract lives at
//     spec/proto, itself under this prefix) — the ONE opencharly dependency the
//     host mechanism code may reach for.
//   - github.com/opencharly/charly is THIS repo's own module tree.
//   - github.com/opencharly/plugin-* is a STANDALONE plugin module
//     (github.com/opencharly/plugin-<name>/candy/<name>): only the registration of a
//     built-in plugin may import one, and core has none. The prefix is deliberately narrow (plugin- only):
//     it cannot be a loophole for the sdk ban below.
//
// Core may also import the sdk packages of allowedSDKStorePrefix and allowedSDKHostPackages (DESIGN §3), and no other.
var allowedOpencharlyPrefixes = []string{
	"github.com/opencharly/spec",
	"github.com/opencharly/charly",
	"github.com/opencharly/plugin-",
}

// allowedSDKStorePrefix is the store of sdk, the one sdk package core uses.
const allowedSDKStorePrefix = "github.com/opencharly/sdk/storekit"

// allowedSDKHostPackages are the exact sdk packages DESIGN assigns to the host (DESIGN §3,
// §4.6): the root package's in-proc executor for a built-in plugin (D-PROTO-3, D-CORE-4), and
// auditkit, the one audit writer the `audit` host row appends through (D-AUDIT-1). Core imports
// neither: it calls no plugin. Exact paths,
// never a prefix: a new sdk import in core is a reviewed decision.
var allowedSDKHostPackages = []string{
	"github.com/opencharly/sdk",
	"github.com/opencharly/sdk/auditkit",
}

// forbiddenSDKPrefix is the sdk module. A finding about it has a text of its own.
const forbiddenSDKPrefix = "github.com/opencharly/sdk"

// scanImportPurity is the gate's ONE walk: it returns every sdk-mechanism
// violation and every non-allowlist violation under root. It takes a root so a
// fixture can drive exactly the predicate the real tree is judged by.
func scanImportPurity(root string) (sdkViolations, otherViolations []string, err error) {
	walkErr := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base != "." && (base == "testdata" || strings.HasPrefix(base, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		fset := token.NewFileSet()
		f, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", path, parseErr)
		}

		for _, imp := range f.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			line := fset.Position(imp.Pos()).Line

			if isStdlibImport(importPath) {
				continue
			}
			// The store (D-CORE-1, D-SDK-1) and the packages of allowedSDKHostPackages are the sdk of core.
			if hasAllowedPrefix(importPath, []string{allowedSDKStorePrefix}) || slices.Contains(allowedSDKHostPackages, importPath) {
				continue
			}
			if importPath == forbiddenSDKPrefix || strings.HasPrefix(importPath, forbiddenSDKPrefix+"/") {
				sdkViolations = append(sdkViolations, fmt.Sprintf(
					"%s:%d: forbidden import %q — the sdk mechanism kits (and the sdk root plugin-authoring package) are for PLUGINS, never the host; charly/ core imports spec/* + proto only",
					path, line, importPath))
				continue
			}
			if hasAllowedPrefix(importPath, allowedOpencharlyPrefixes) || hasAllowedPrefix(importPath, allowedThirdPartyPrefixes) || isStandalonePluginModule(importPath) {
				continue
			}
			otherViolations = append(otherViolations, fmt.Sprintf(
				"%s:%d: import %q is not on the reviewed allowlist (add it to allowedThirdPartyPrefixes/allowedOpencharlyPrefixes with a justification, or remove the import)",
				path, line, importPath))
		}
		return nil
	})
	return sdkViolations, otherViolations, walkErr
}

// TestImportPurity_HostImportsOnlySpecAndVettedThirdParty judges the imports of every .go file in
// charly/, tests included.
func TestImportPurity_HostImportsOnlySpecAndVettedThirdParty(t *testing.T) {
	sdkViolations, otherViolations, err := scanImportPurity(".")
	if err != nil {
		t.Fatalf("walk charly/ for import purity: %v", err)
	}

	sort.Strings(sdkViolations)
	sort.Strings(otherViolations)

	if len(sdkViolations) > 0 {
		t.Errorf("IMPORT-PURITY gate: %d github.com/opencharly/sdk import(s) in charly/ core:\n%s",
			len(sdkViolations), strings.Join(sdkViolations, "\n"))
	}
	if len(otherViolations) > 0 {
		t.Errorf("IMPORT-PURITY gate: %d import(s) outside the reviewed allowlist:\n%s",
			len(otherViolations), strings.Join(otherViolations, "\n"))
	}
}

// TestImportPurity_StoreIsTheOnlySDKMechanismTheWalkPermits drives the gate's OWN walk over a
// fixture tree: sdk/storekit and its subpackages pass, sdk/storekitfoo (a different module path,
// not a subpackage) and every other sdk kit are reported. Without the gate's store branch
// the fixture's store.go is reported, and this test fails.
func TestImportPurity_StoreIsTheOnlySDKMechanismTheWalkPermits(t *testing.T) {
	root := t.TempDir()
	write := func(name, imp string) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("package fixture\n\nimport _ \""+imp+"\"\n"), 0o644); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
		return path
	}
	store := write("store.go", "github.com/opencharly/sdk/storekit")
	sub := write("store_sub.go", "github.com/opencharly/sdk/storekit/sub")
	near := write("near_miss.go", "github.com/opencharly/sdk/storekitfoo")
	kit := write("kit.go", "github.com/opencharly/sdk/kit")

	sdkViolations, _, err := scanImportPurity(root)
	if err != nil {
		t.Fatalf("scan the fixture: %v", err)
	}
	flagged := func(path string) bool {
		for _, v := range sdkViolations {
			if strings.HasPrefix(v, path+":") {
				return true
			}
		}
		return false
	}
	if flagged(store) || flagged(sub) {
		t.Fatalf("the walk rejected sdk/storekit — D-CORE-1's store instance cannot be built in core:\n%s", strings.Join(sdkViolations, "\n"))
	}
	for _, want := range []string{near, kit} {
		if !flagged(want) {
			t.Fatalf("the walk permitted %s — the store exception is a subpackage prefix, not a word", want)
		}
	}
}

// isStdlibImport reports whether importPath is a standard-library import: its
// first path segment carries no dot (every non-stdlib module root is a
// registrable domain, which always contains a dot — cuelang.org, github.com,
// golang.org, google.golang.org, gopkg.in, …).
func isStdlibImport(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

// isStandalonePluginModule reports whether importPath is a STANDALONE plugin
// module, github.com/opencharly/plugin-<name>/candy/<name>. The shape is precise
// (kind-prefixed repo + /candy/ subpath) so it cannot be a loophole for the
// sdk ban or an unvetted third-party module.
func isStandalonePluginModule(importPath string) bool {
	return strings.HasPrefix(importPath, "github.com/opencharly/plugin-") &&
		strings.Contains(importPath, "/candy/")
}

// hasAllowedPrefix reports whether importPath equals one of prefixes, or is a
// subpackage of one (prefix + "/...").
func hasAllowedPrefix(importPath string, prefixes []string) bool {
	for _, p := range prefixes {
		if importPath == p || strings.HasPrefix(importPath, p+"/") {
			return true
		}
	}
	return false
}

// TestZeroAliases_NoAliasFilesInCharlyCore: no file of aliases stands in charly/.
func TestZeroAliases_NoAliasFilesInCharlyCore(t *testing.T) {
	var found []string
	for _, pattern := range []string{"*_aliases.go", "*_alias.go"} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		found = append(found, matches...)
	}
	if len(found) == 0 {
		return
	}
	sort.Strings(found)
	t.Errorf("ZERO-ALIASES gate: %d alias file(s) present in charly/ core — an alias means the call site is mislocated; move it into its owning plugin, never re-export it:\n%s",
		len(found), strings.Join(found, "\n"))
}

var aliasFormTargetImportPaths = []string{
	"github.com/opencharly/spec/spec",
	"github.com/opencharly/spec/ops",
	"github.com/opencharly/spec/schema",
}

// aliasFormTargetQualifiers resolves astF's imports to the set of local qualifier names bound to
// any of aliasFormTargetImportPaths, so the gate follows a renamed import (`import myspec
// "github.com/opencharly/spec/spec"`) and ignores an unrelated package merely named "spec" by
// coincidence.
func aliasFormTargetQualifiers(astF *ast.File) map[string]bool {
	qualifiers := map[string]bool{}
	for _, imp := range astF.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		targeted := false
		for _, target := range aliasFormTargetImportPaths {
			if path == target {
				targeted = true
				break
			}
		}
		if !targeted {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		qualifiers[name] = true
	}
	return qualifiers
}

// aliasFormViolationsInSpec inspects one type/var/const ValueSpec/TypeSpec for the re-export
// alias shape (`type X = q.Y` / `var x = q.Y` / `const x = q.Y` where q is a target-package
// qualifier). Returns the formatted violation string, or "" if spec isn't a violation.
func aliasFormViolationInSpec(f string, fset *token.FileSet, tok token.Token, spec ast.Spec, qualifiers map[string]bool) string {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		// `type X = spec.Y` (an ALIAS decl — s.Assign is set) whose RHS is a bare selector into
		// the target package. `type X spec.Y` (a DEFINITION, s.Assign unset — a genuinely new
		// named type, not a re-export) is NOT flagged.
		if !s.Assign.IsValid() {
			return ""
		}
		sel, ok := s.Type.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok || !qualifiers[x.Name] {
			return ""
		}
		pos := fset.Position(s.Pos())
		return fmt.Sprintf("%s:%d: type %s = %s.%s", f, pos.Line, s.Name.Name, x.Name, sel.Sel.Name)
	case *ast.ValueSpec:
		if len(s.Names) != 1 || len(s.Values) != 1 {
			return "" // multi-name/multi-value specs are never a bare re-export shape
		}
		sel, ok := s.Values[0].(*ast.SelectorExpr)
		if !ok {
			return "" // a call, composite literal, or closure — a legitimate binding
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok || !qualifiers[x.Name] {
			return ""
		}
		pos := fset.Position(s.Pos())
		kw := "var"
		if tok == token.CONST {
			kw = "const"
		}
		return fmt.Sprintf("%s:%d: %s %s = %s.%s", f, pos.Line, kw, s.Names[0].Name, x.Name, sel.Sel.Name)
	}
	return ""
}

// TestNoAliasForms_ZeroPackageLevelReexports: no top-level `type X = spec.Y`, `var x = spec.Y` or `const x = spec.Y`
// stands in a file of charly/. A call, a composite literal and a closure are bindings of their own and may.
func TestNoAliasForms_ZeroPackageLevelReexports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var violations []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		astF, err := parser.ParseFile(fset, f, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}

		qualifiers := aliasFormTargetQualifiers(astF)
		if len(qualifiers) == 0 {
			continue // file doesn't import any target package at all
		}

		for _, decl := range astF.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || (gd.Tok != token.TYPE && gd.Tok != token.VAR && gd.Tok != token.CONST) {
				continue
			}
			for _, spec := range gd.Specs {
				if v := aliasFormViolationInSpec(f, fset, gd.Tok, spec, qualifiers); v != "" {
					violations = append(violations, v)
				}
			}
		}
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Errorf("ZERO-ALIASES form gate: %d inline re-export alias form(s) of %s in charly/ core — a bare `type X = spec.Y` / `var x = spec.Y` / `const x = spec.Y` top-level declaration means the call site is mislocated; repoint every caller to spec.Y directly and delete the alias, never re-export it:\n%s",
			len(violations), strings.Join(aliasFormTargetImportPaths, ", "), strings.Join(violations, "\n"))
	}
}
