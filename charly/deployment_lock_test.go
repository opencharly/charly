package main

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// aStateRoot isolates the state root of the test, where the deployment locks are files (D-LAW-6).
func aStateRoot(t *testing.T) {
	t.Helper()
	t.Setenv("CHARLY_STATE_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

// TestTheDeploymentLockFailsAtOnceNamingTheHolder (D-DEP-4): a second mutator fails at once, and its error names the
// process that holds the lock; another deployment's lock is its own, and the release hands the lock on.
func TestTheDeploymentLockFailsAtOnceNamingTheHolder(t *testing.T) {
	aStateRoot(t)
	release, err := lockDeployment("db")
	if err != nil {
		t.Fatal(err)
	}
	again, err := lockDeployment("db")
	if again != nil || err == nil || !strings.Contains(err.Error(), "db") || !strings.Contains(err.Error(), "still held by") || !strings.Contains(err.Error(), "pid ") {
		t.Errorf("a second lock of db: %v; want it naming the holder", err)
	}
	other, err := lockDeployment("web")
	if err != nil {
		t.Errorf("another deployment's lock: %v", err)
	} else {
		_ = other()
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	third, err := lockDeployment("db")
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	_ = third()
}

// TestTheDeploymentLockIsOneForTheWholeCommand (D-DEP-4): a command that already holds the lock takes no second
// one, and its no-op release does not end the lock; the one that took it ends it once.
func TestTheDeploymentLockIsOneForTheWholeCommand(t *testing.T) {
	aStateRoot(t)
	first, rel1, err := holdDeployment(context.Background(), "db")
	if err != nil {
		t.Fatal(err)
	}
	_, rel2, err := holdDeployment(first, "db")
	if err != nil {
		t.Errorf("the same command takes the lock again: %v", err)
	}
	if _, err := lockDeployment("db"); err == nil {
		t.Errorf("while the command holds it, another mutator took it")
	}
	if err := rel2(); err != nil {
		t.Errorf("the no-op release: %v", err)
	}
	if _, err := lockDeployment("db"); err == nil {
		t.Errorf("the no-op release ended the command's lock")
	}
	if err := rel1(); err != nil {
		t.Fatalf("the release: %v", err)
	}
	if err := rel1(); err != nil {
		t.Errorf("a second release of the same lock: %v", err)
	}
	next, err := lockDeployment("db")
	if err != nil {
		t.Fatalf("after the command ends: %v", err)
	}
	_ = next()
}

// TestTheDeploymentLockRefusesANameNoDeploymentHas (D-DEP-4): an identity that is no name is refused before any file
// is made.
func TestTheDeploymentLockRefusesANameNoDeploymentHas(t *testing.T) {
	aStateRoot(t)
	for _, identity := range []spec.Ref{"", ".", "..", "a/b", `a\b`} {
		if release, err := lockDeployment(identity); release != nil || err == nil || !strings.Contains(err.Error(), "is not a name") {
			t.Errorf("lockDeployment(%q): %v", identity, err)
		}
	}
}

// TestAMutatingCommandLocksTheDeploymentItsFirstPlaceArgumentNames (D-CLI-8, D-DEP-4): the identity is the first
// argument in `place` where that is a reference, under the words of the row for a subcommand; a command that does not
// mutate, or whose first argument in `place` is no reference, names none.
func TestAMutatingCommandLocksTheDeploymentItsFirstPlaceArgumentNames(t *testing.T) {
	row := func(rest string) string {
		return "// It.\n#XSubcommand: schema.#CommandRow & {deadline: \"1m\", " + rest + "}\n"
	}
	callTo := func(t *testing.T, definition string, words ...string) (spec.Ref, bool) {
		t.Helper()
		def, err := defined(t, definition)
		if err != nil {
			t.Fatal(err)
		}
		call, err := def.read(words)
		if err != nil {
			t.Fatal(err)
		}
		return call.mutatedDeployment()
	}
	if got, ok := callTo(t, row("mutates: true, argument: close({\n// N.\nn!: schema.#Ref @ref(pod, vm)\n// F.\nf?: string}), place: [\"n\", \"f\"]"), "app"); !ok || got != "app" {
		t.Errorf("the mutating row: %q, %v; want app", got, ok)
	}
	if got, ok := callTo(t, row("argument: close({\n// N.\nn!: schema.#Ref @ref(pod)}), place: [\"n\"]"), "app"); ok {
		t.Errorf("a command that only reads names %q", got)
	}
	if got, ok := callTo(t, row("mutates: true, argument: close({\n// N.\nn!: string\n// T.\nt!: schema.#Ref @ref(pod)}), place: [\"n\", \"t\"]"), "app", "x"); ok {
		t.Errorf("a first argument in place that is no reference names %q", got)
	}
	sub := "// It.\n#XSubcommand: schema.#CommandTable & {\n// S.\nset: {deadline: \"1m\", mutates: true, argument: close({\n// N.\nn!: schema.#Ref @ref(pod)}), place: [\"n\"]}}\n"
	if got, ok := callTo(t, sub, "set", "web"); !ok || got != "web" {
		t.Errorf("the subcommand's config: %q, %v; want web", got, ok)
	}
}
