package main

// The IMPORT-PURITY + ZERO-ALIASES gate — the mechanical enforcement of AGENTS.md's
// "Core is a PLUGIN HOST" standing rules: rather than
// pinning charly/'s file SET, this gate asserts every file's IMPORT SURFACE
// directly. charly/ is the plugin HOST — it loads plugins, dispatches to
// plugins, and brokers the wire; of sdk it imports the store and the packages a host needs, and it must carry no
// re-export alias file OR re-export alias FORM: a filename glob cannot see a re-export
// hiding in an innocuously-named file, or an inline `type X = spec.Y`/`var x = spec.Y`/
// `const x = spec.Y` top-level declaration anywhere in charly/.
// TestNoAliasForms_ZeroPackageLevelReexports below matches the SHAPE, not the filename.
//
// An import outside the lists below fails with its file and line.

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
	"google.golang.org/grpc",     // host service gRPC transport (internal/hostsvc, plugin_host_service.go)
	"go.yaml.in/yaml/v4",         // comment-preserving *yaml.Node edits (tests, spec helpers)
	"gopkg.in/yaml.v3",           // comment-preserving *yaml.Node edits (manifest decode)
}

// allowedOpencharlyPrefixes are the modules of the org core may import whole: spec, the contract of every host and
// plugin, and core itself. Of sdk, which core is built on (D-MOD-1), it may import the store
// (allowedSDKStorePrefix) and the packages of allowedSDKHostPackages; the rest is what a plugin is built with.
//
// An import of another sdk package passes only in a file residualSDKImportSites names, with the change that ends
// it. A named file that does not import its package fails.
var allowedOpencharlyPrefixes = []string{
	"github.com/opencharly/spec",
	"github.com/opencharly/charly",
}

// allowedSDKStorePrefix is the ONE sdk mechanism core builds on: the store, whose own import set
// is stdlib plus `spec/lock`, nothing else. Every other sdk kit stays forbidden except
// allowedSDKHostPackages, and the residual inventory below covers relocated call sites that must
// name an exit.
const allowedSDKStorePrefix = "github.com/opencharly/sdk/storekit"

// allowedSDKHostPackages are the exact sdk packages DESIGN assigns to the host (DESIGN §3,
// §4.6): the root package's in-proc executor for a built-in plugin (D-PROTO-3, D-CORE-4), and
// auditkit, the one audit writer the `audit` host row appends through (D-AUDIT-1). Exact paths,
// never a prefix: a new sdk import in core is a reviewed decision.
var allowedSDKHostPackages = []string{
	"github.com/opencharly/sdk",
	"github.com/opencharly/sdk/auditkit",
}

// residualSDKImportSites is the INVENTORY of core's residual sdk-kit imports after a relocation:
// one entry per file, naming the call sites it carries and the exit that dissolves them. It is
// EVIDENCE, and the KEY is the path form the gate itself uses: the walk in
// TestImportPurity_HostImportsOnlySpecAndVettedThirdParty is rooted at charly/, so a key is
// charly/-relative ("plugin_running.go"), NOT repo-relative. An entry without a named exit is a
// boundary-law violation rather than debt.
//
// What core still names is the build of a plugin from source, which the build cache of the sdk owns.
var residualSDKImportSites = map[string]struct {
	Kit   string
	Sites []string
	Exit  string
}{
	"plugin_running.go": {
		Kit:   "github.com/opencharly/sdk/buildcache",
		Sites: []string{"pluginBinary, which builds a plugin whose source is on this host"},
		Exit:  "the build of a plugin from source moves out of the sdk, whose baking of plugins into an image is the only other user",
	},
}

// forbiddenSDKPrefix names the ONE forbidden opencharly module — checked
// explicitly (ahead of the generic allowlist test) so a violation's failure
// message calls out the sdk import by name, rather than folding into the
// generic "not on the allowlist" message.
const forbiddenSDKPrefix = "github.com/opencharly/sdk"

// TestImportPurity_HostImportsOnlySpecAndVettedThirdParty walks every .go file
// in charly/ (prod AND test, package main plus internal/pluginsgen) and
// asserts its imports are all stdlib, the reviewed third-party allowlist,
// github.com/opencharly/{spec,charly}, or the reviewed sdk packages — never any
// other github.com/opencharly/sdk package.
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
			// The ONE sdk mechanism core builds on is the store (D-CORE-1, D-SDK-1); every other
			// sdk import is reported by this walk. A relocated mechanism's residual call sites are
			// not allowlisted HERE: they are TRACKED in residualSDKImportSites above and classified
			// by the dedicated test below, which is what keeps loosening from being mistaken for a
			// reviewed boundary.
			if hasAllowedPrefix(importPath, []string{allowedSDKStorePrefix}) || slices.Contains(allowedSDKHostPackages, importPath) {
				continue
			}
			if importPath == forbiddenSDKPrefix || strings.HasPrefix(importPath, forbiddenSDKPrefix+"/") {
				sdkViolations = append(sdkViolations, fmt.Sprintf(
					"%s:%d: forbidden import %q — the sdk mechanism kits (and the sdk root plugin-authoring package) are for PLUGINS, never the host; charly/ core imports spec/* + proto only",
					path, line, importPath))
				continue
			}
			if hasAllowedPrefix(importPath, allowedOpencharlyPrefixes) || hasAllowedPrefix(importPath, allowedThirdPartyPrefixes) || isPluginRegistration(path, importPath) {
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

func TestImportPurity_HostImportsOnlySpecAndVettedThirdParty(t *testing.T) {
	sdkViolations, otherViolations, err := scanImportPurity(".")
	if err != nil {
		t.Fatalf("walk charly/ for import purity: %v", err)
	}

	sort.Strings(sdkViolations)
	sort.Strings(otherViolations)

	// ⚑ THIS IS WHERE THE GATE'S VERDICT SPACE CHANGES, and it does so by design: a DECLARED
	// residual import is reported below as tracked debt and does NOT fail; an UNDECLARED one fails
	// hard. Stated plainly so no reader has to infer the permission from a t.Logf: a file named in
	// residualSDKImportSites IS permitted to import its declared kit, keyed per file.
	untracked := make([]string, 0, len(sdkViolations))
	var tracked []string
	for _, v := range sdkViolations {
		if declaredByInventory(v) {
			tracked = append(tracked, v)
			continue
		}
		untracked = append(untracked, v)
	}

	if len(untracked) > 0 {
		t.Errorf("IMPORT-PURITY gate: %d UNDECLARED github.com/opencharly/sdk import(s) in charly/ core — a residual call site must be declared in residualSDKImportSites with a named exit:\n%s",
			len(untracked), strings.Join(untracked, "\n"))
	}
	// EVERY declared row must actually be HIT by this walk — otherwise the inventory has drifted
	// from the tree in the direction that matters most: a row kept alive by nothing, while the
	// declared permission is the only thing keeping a real import out of the failure list. With the
	// permission explicit, this assertion is what makes the two directions symmetric.
	hit := map[string]bool{}
	for _, v := range tracked {
		if p, _, ok := strings.Cut(v, ":"); ok {
			hit[p] = true
		}
	}
	for file := range residualSDKImportSites {
		if !hit[file] {
			t.Errorf("IMPORT-PURITY inventory: residualSDKImportSites declares %q, but the walk found no github.com/opencharly/sdk import there — the row is doing nothing (remove it, or the file it names was missed)", file)
		}
	}
	if len(tracked) > 0 {
		t.Logf("IMPORT-PURITY debt (tracked, with named exits): %d residual sdk import(s):\n%s",
			len(tracked), strings.Join(tracked, "\n"))
	}
	if len(otherViolations) > 0 {
		t.Errorf("IMPORT-PURITY gate: %d import(s) outside the reviewed allowlist:\n%s",
			len(otherViolations), strings.Join(otherViolations, "\n"))
	}
}

// TestImportPurity_StoreIsTheOnlySDKMechanismTheWalkPermits drives the gate's OWN walk over a
// fixture tree: sdk/storekit and its subpackages pass, sdk/storekitfoo (a different module path,
// not a subpackage) and every other sdk kit are reported. Removing the gate's store branch leaves
// the fixture's store.go flagged, so this test fails with it.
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

// TestOnlyTheRegistrationImportsAPlugin: the generated registration may import a built-in plugin, and no other
// file of core may.
func TestOnlyTheRegistrationImportsAPlugin(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"plugins_generated.go", "other.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package fixture\n\nimport _ \"github.com/opencharly/plugin-lamp\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, others, err := scanImportPurity(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(others) != 1 || !strings.HasPrefix(others[0], filepath.Join(root, "other.go")+":3:") {
		t.Errorf("violations = %v, want the one of other.go", others)
	}
}

// TestResidualSDKImports_DeclaredAndStillLive keeps the debt honest in BOTH directions, which is
// the whole point of tracking it mechanically rather than citing it in prose:
//   - every declared entry must name a kit, at least one call site, and a NAMED EXIT (an entry
//     without an exit is a boundary-law violation wearing a tracker's clothes);
//   - every declared file must ACTUALLY import the kit it declares — a stale entry describes
//     another tree;
//   - an entry for a file that does not exist is the same defect.
//
// It does not decide whether the debt is acceptable.
func TestResidualSDKImports_DeclaredAndStillLive(t *testing.T) {
	if len(residualSDKImportSites) == 0 {
		return // no debt: nothing to check
	}
	for file, entry := range residualSDKImportSites {
		if entry.Kit == "" {
			t.Errorf("residualSDKImportSites[%q]: no kit named", file)
		}
		if len(entry.Sites) == 0 {
			t.Errorf("residualSDKImportSites[%q]: no call site named — an inventory row must say WHICH site carries the import", file)
		}
		if entry.Exit == "" {
			t.Errorf("residualSDKImportSites[%q]: no exit named — an entry without an exit is a boundary-law violation", file)
		}

		data, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("residualSDKImportSites[%q]: declared file is not readable — a stale inventory row: %v", file, err)
			continue
		}
		if !strings.Contains(string(data), `"`+entry.Kit+`"`) {
			t.Errorf("residualSDKImportSites[%q]: declares kit %q but that file does NOT import it — the debt is PAID for this entry; remove the row", file, entry.Kit)
		}
	}
}

// declaredByInventory reports whether a violation string (formatted "<relpath>:<line>: …") names a
// file that the residual inventory declares.
func declaredByInventory(violation string) bool {
	path, _, ok := strings.Cut(violation, ":")
	if !ok {
		return false
	}
	_, declared := residualSDKImportSites[path]
	return declared
}

// isStdlibImport reports whether importPath is a standard-library import: its
// first path segment carries no dot (every non-stdlib module root is a
// registrable domain, which always contains a dot — cuelang.org, github.com,
// golang.org, google.golang.org, gopkg.in, …).
func isStdlibImport(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

// isPluginRegistration: only the generated registration of the built-in plugins imports one (D-MOD-1).
func isPluginRegistration(file, importPath string) bool {
	return filepath.Base(file) == "plugins_generated.go" && strings.HasPrefix(importPath, "github.com/opencharly/plugin-")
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

// TestZeroAliases_NoAliasFilesInCharlyCore is the standing v2 ZERO-ALIASES
// gate, absorbed into this rewrite: no charly/*_aliases.go (or a stray
// *_alias.go) re-export file may exist. An alias means the call site is
// mislocated — the fix is MOVING the call site into its owning plugin, never
// re-exporting it. Currently vacuously green (no alias files remain); the
// assertion keeps it that way.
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

// aliasFormTargetImportPaths are the packages of spec whose names core uses as they are: the wire types, the
// method names and the embedded schema. The gate goes by the resolved import path, so an import under another
// name is judged too.
var aliasFormTargetImportPaths = []string{
	"github.com/opencharly/spec/spec",
	"github.com/opencharly/spec/ops",
	"github.com/opencharly/spec/schema",
}

// TestNoAliasForms_ZeroPackageLevelReexports is the FORM-based half of the ZERO-ALIASES gate:
// TestZeroAliases_NoAliasFilesInCharlyCore catches a re-export file by its name; this one parses every non-test
// file and fails on a top-level type, var or const whose value is exactly a name of one of those packages. A call,
// a composite literal and a closure are bindings, not aliases. A grouped declaration is judged name by name.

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
