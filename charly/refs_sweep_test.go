package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

// refs_sweep_test.go — the repository references of this tree.
//
// A candy has its own repository when a pin `@github.com/opencharly/<kind>-<name>` stands anywhere in the
// tree. Every `require:` and `candy:` entry then names it by that pin, and every pin resolves at its tag. A
// `check-*` candy is a fixture of this repository and is named bare.

var (
	// remoteRefRe matches @github.com/opencharly/<path>:v<calver> pins.
	remoteRefRe = regexp.MustCompile(`@github\.com/opencharly/([a-zA-Z0-9._/-]+):v[0-9]+\.[0-9]+\.[0-9]+`)
	// movedPinRe matches KIND-PREFIXED standalone repo pins (layer-|pod-|vm-|box-).
	movedPinRe = regexp.MustCompile(`@github\.com/opencharly/(layer|pod|vm|box)-([a-z0-9-]+):v[0-9]+\.[0-9]+\.[0-9]+`)
	// bareListItemRe matches a bare `- <name>` list item (no @, no /, no :).
	bareListItemRe = regexp.MustCompile(`^-\s+([a-z][a-z0-9-]*)\s*(?:#.*)?$`)
	// candyListKeyRe matches a require:/candy: list header line.
	candyListKeyRe = regexp.MustCompile(`^\s*(require|candy):\s*$`)
	// blockScalarKeyRe matches a mapping key whose value is a YAML block scalar
	// (`key: |` / `key: >`, with optional chomping/indent indicators).
	blockScalarKeyRe = regexp.MustCompile(`^(\s*)[^\s#][^:]*:\s*[|>][+-]?[0-9]*\s*(?:#.*)?$`)
)

// stripBlockScalarBodies replaces the body of every YAML block scalar (the
// indented lines under a `key: |` / `key: >`) with empty lines, so the raw-text
// sweep never flags a bare candy-list name that lives inside embedded
// documentation — a candy's `content:` skill block, whose fenced markdown
// example legitimately lists candy names. A live
// `require:`/`candy:` list is never a block-scalar body, so nothing that the
// sweep is meant to catch is hidden.
func stripBlockScalarBodies(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, len(lines))
	scalarIndent := -1
	for i, ln := range lines {
		if scalarIndent >= 0 {
			if strings.TrimSpace(ln) == "" || indentOf(ln) > scalarIndent {
				continue // blank or inside the block scalar → drop
			}
			scalarIndent = -1
		}
		if m := blockScalarKeyRe.FindStringSubmatch(ln); m != nil {
			scalarIndent = len(m[1])
			out[i] = ln
			continue
		}
		out[i] = ln
	}
	return strings.Join(out, "\n")
}

func indentOf(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

// collectRefs walks every charly.yml under the repo root (candy/**, box/**,
// box/*/box/** and the root manifest) and returns:
//   - movedBare: bare `- <name>` candy-list items whose candy has a standalone
//     kind-prefixed pin elsewhere in the tree, and
//   - pins: every remote @github.com/opencharly/... ref with its repo+version.
func collectRefs(repoRoot string) (movedBare []string, pins []string) {
	var ymls []string
	ymls = append(ymls, filepath.Join(repoRoot, "charly.yml"))
	for _, pat := range []string{
		filepath.Join(repoRoot, "candy", "*", "charly.yml"),
		filepath.Join(repoRoot, "box", "*", "charly.yml"),
		filepath.Join(repoRoot, "box", "*", "box", "*", "charly.yml"),
	} {
		m, _ := filepath.Glob(pat)
		ymls = append(ymls, m...)
	}

	// Pass 1: collect every kind-prefixed standalone pin in the tree → the moved set.
	moved := map[string]bool{} // bare candy name → moved
	for _, f := range ymls {
		b, err := os.ReadFile(f)
		if err != nil {
			continue // box submodule placeholder dirs glob fine but read as dirs
		}
		for _, m := range movedPinRe.FindAllStringSubmatch(stripBlockScalarBodies(string(b)), -1) {
			moved[m[2]] = true // kind in m[1], name in m[2]
		}
	}

	// Pass 2: walk require:/candy: lists; flag bare items for moved candies,
	// collect every remote pin. Block-scalar bodies are dropped first so a bare
	// name inside embedded documentation (a skill's fenced markdown example) is
	// never a false positive.
	for _, f := range ymls {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		lines := strings.Split(stripBlockScalarBodies(string(b)), "\n")
		inList := false
		for _, ln := range lines {
			trimmed := strings.TrimSpace(ln)
			if candyListKeyRe.MatchString(trimmed) {
				inList = true
				continue
			}
			if inList {
				// A non-empty non-list line ends the list block.
				if trimmed != "" && !strings.HasPrefix(trimmed, "-") && !strings.HasPrefix(trimmed, "#") {
					inList = false
				} else if m := bareListItemRe.FindStringSubmatch(trimmed); m != nil {
					if moved[m[1]] {
						movedBare = append(movedBare, fmt.Sprintf("%s: - %s", f, m[1]))
					}
				}
			}
		}
		pins = append(pins, remoteRefRe.FindAllString(stripBlockScalarBodies(string(b)), -1)...)
	}
	slices.Sort(movedBare)
	movedBare = slices.Compact(movedBare)
	slices.Sort(pins)
	pins = slices.Compact(pins)
	return movedBare, pins
}

// TestNoBareNameOfACandyWithARepository needs only the tree, no network.
func TestNoBareNameOfACandyWithARepository(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Dir(wd)
	movedBare, _ := collectRefs(repoRoot)
	if len(movedBare) > 0 {
		t.Fatalf("a candy with its own repository is named bare:\n  %s",
			strings.Join(movedBare, "\n  "))
	}
	t.Logf("sweep: zero bare refs to moved candies across %s", repoRoot)
}

// TestEveryPinOfTheTreeResolves fetches each pin the way a load does. A cold cache downloads each repository
// at each tag once.
func TestEveryPinOfTheTreeResolves(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Dir(wd)
	_, pins := collectRefs(repoRoot)
	if len(pins) == 0 {
		t.Skip("no remote pins in this tree")
	}

	unique := map[string]bool{}
	var failures []string

	// Each miss is a network round trip, and the tree has hundreds of pins: each is resolved once, and
	// several at a time, so a cold cache stays well inside the time go test allows the package.
	type job struct{ pin, repo, version string }
	var jobs []job
	for _, pin := range pins {
		parsed := spec.ParseRemoteRef(pin)
		if parsed.RepoPath == "" || parsed.Version == "" {
			failures = append(failures, fmt.Sprintf("unparseable pin %q", pin))
			continue
		}
		key := parsed.RepoPath + ":" + parsed.Version
		if unique[key] {
			continue
		}
		unique[key] = true
		jobs = append(jobs, job{pin: pin, repo: parsed.RepoPath, version: parsed.Version})
	}

	// Bounded: the point is to overlap network latency, not to open hundreds of sockets at a
	// remote we do not own.
	const workers = 12
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	ch := make(chan job)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				path, err := coreEnsureRepoDownloaded(j.repo, j.version)
				mu.Lock()
				if err != nil {
					failures = append(failures, fmt.Sprintf("%s: %v", j.pin, err))
				} else {
					t.Logf("resolved %s -> %s", j.pin, path)
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()

	if len(failures) > 0 {
		t.Fatalf("%d remote pins failed to resolve at their pinned tag:\n  %s",
			len(failures), strings.Join(failures, "\n  "))
	}
	t.Logf("all %d unique remote pins resolved at their pinned tags (cold-cache downloads shown above)", len(unique))
}

// TestNoPinNamesACandyOfThisRepository — only a `check-*` fixture stands in this repository. The `box/*` trees
// are repositories of their own and are not read.
func TestNoPinNamesACandyOfThisRepository(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Dir(wd)
	ymls := append([]string{filepath.Join(repoRoot, "charly.yml")}, func() (r []string) {
		m, _ := filepath.Glob(filepath.Join(repoRoot, "candy", "*", "charly.yml"))
		return m
	}()...)
	re := regexp.MustCompile(`-\s+'?@github\.com/opencharly/charly/candy/([a-z0-9-]+)`)
	var stale []string
	for _, f := range ymls {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			name := m[1]
			if strings.HasPrefix(name, "check-") {
				continue
			}
			stale = append(stale, fmt.Sprintf("%s: %s", f, m[0]))
		}
	}
	if len(stale) > 0 {
		t.Fatalf("stale in-repo candy pins (charly/candy/<name>) survive for non-fixture candies:\n  %s",
			strings.Join(stale, "\n  "))
	}
	t.Logf("no stale in-repo charly/candy pins outside the check-* fixtures")
}

// TestTheSweepReadsATreeWithoutItsBoxes — a `box/*` submodule may be an empty directory.
func TestTheSweepReadsATreeWithoutItsBoxes(t *testing.T) {
	repoRoot := t.TempDir()
	// The fixture IS the precondition: a write that silently failed would make the
	// walker terminate on an empty tree and pass for the wrong reason.
	mustWrite(t, filepath.Join(repoRoot, "charly.yml"),
		"discover:\n  - path: candy\n    recursive: true\n")
	if err := os.MkdirAll(filepath.Join(repoRoot, "candy", "keepalive"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(repoRoot, "candy", "keepalive", "charly.yml"),
		"keepalive:\n  candy:\n    - base: quay.io/fedora/fedora:43\n    - '@github.com/opencharly/pod-keepalive:v2026.237.100'\n")
	movedBare, pins := collectRefs(repoRoot)
	if len(movedBare) != 0 {
		t.Fatalf("bare moved ref: %v", movedBare)
	}
	if len(pins) != 1 {
		t.Fatalf("expected 1 pin, got %d", len(pins))
	}
	_ = proc.RepoOverrideEnv // keep the import alive for parity with the resolver test
}
