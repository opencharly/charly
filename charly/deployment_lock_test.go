package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/opencharly/spec/lock"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// lockingCommand is a plugin that serves a command: while its run is in flight it asks for a deployment's lock
// and records whether core already holds it.
type lockingCommand struct {
	pb.UnimplementedCharlyServer
	identity spec.Ref
	asked    atomic.Bool
	held     atomic.Bool
	refusal  atomic.Pointer[string]
}

func (p *lockingCommand) Run(stream pb.Charly_RunServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	release, err := lockDeployment(p.identity)
	if err == nil {
		_ = release()
	} else {
		text := err.Error()
		p.refusal.Store(&text)
		p.held.Store(strings.Contains(text, "held by"))
	}
	p.asked.Store(true)
	return stream.Send(&pb.TerminalFrame{StreamJson: []byte(`{"exit":{"exit_status":0}}`)})
}

// TestAMutatingCommandHoldsItsDeploymentLockForItsWholeRun (D-DEP-4): a command whose row mutates the deployment
// its first place argument names takes that deployment's lock before the plugin runs and holds it until the plugin
// answers; another mutator fails naming the holder while the command runs, and the lock is free after it ends.
func TestAMutatingCommandHoldsItsDeploymentLockForItsWholeRun(t *testing.T) {
	aStateRoot(t)
	src := wordSource(t, map[string]map[string]string{
		"github.com/acme/plugin-lock:v1": withCommands("// Apply the deployment.\n#ApplySubcommand: schema.#CommandRow & {deadline: \"1m\", mutates: true, place: [\"n\"], argument: close({\n// N.\nn!: schema.#Ref @ref(pod)})}\n", "lock:\n  module: example.com/lock\n  provide: {subcommand: {apply: {}}}\n"),
	})
	dir := writeTree(t, map[string]string{"charly.yml": "plugin: {lock: '@github.com/acme/plugin-lock:v1'}\n"})
	r, err := openProject(dir, filepath.Join(t.TempDir(), "charly.yml"), nil, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	plugin := &lockingCommand{identity: "app"}
	running(t, "github.com/acme/plugin-lock@v1", overSocket(t, plugin), "subcommand:apply", "run")
	c, ok := parsedCommand(t, r, "lock.apply", "app")
	if !ok {
		t.Fatal("the command is not in the grammar")
	}
	if err := dispatchCommand(typedHere(t), c, "text"); err != nil {
		t.Fatal(err)
	}
	if !plugin.asked.Load() {
		t.Fatal("the plugin ran no command")
	}
	if !plugin.held.Load() {
		t.Fatalf("while the command ran its deployment's lock was free: %v", plugin.refusal.Load())
	}
	release, err := lockDeployment("app")
	if err != nil {
		t.Fatalf("after the command the lock is still held: %v", err)
	}
	_ = release()
}

// aStateRoot gives the test a state root of its own, with the locks and the state of its deployments (D-LAW-6). The
// store of the process opens its root once, so the test gets a store of its own too.
func aStateRoot(t *testing.T) {
	t.Helper()
	t.Setenv("CHARLY_STATE_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	store := hostStateStore
	t.Cleanup(func() { hostStateStore = store })
	hostStateStore = statestore.OpenDefault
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
	if again != nil || err == nil || !strings.Contains(err.Error(), "db") || !strings.Contains(err.Error(), "held by") || !strings.Contains(err.Error(), "pid ") {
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

// TestARefusedDeploymentLockLeavesNoWaiter (D-DEP-4): a try that was refused never takes the lock afterwards, so the
// next command gets it as soon as its holder lets go.
func TestARefusedDeploymentLockLeavesNoWaiter(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CHARLY_STATE_HOME", state)
	for n := range 100 {
		release, err := lockDeployment("web")
		if err != nil {
			t.Fatalf("round %d: the lock nobody holds: %v", n, err)
		}
		if _, err := lockDeployment("web"); err == nil {
			t.Fatal("a second holder")
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
		next, err := lock.AcquireFileLock(filepath.Join(state, "deployments", "web.lock"), false)
		if err != nil {
			t.Fatalf("round %d: the refused one took the lock: %v", n, err)
		}
		_ = next()
	}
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

// TestOneCommandTakesItsDeploymentLockOnceUnderConcurrentCalls (D-DEP-4, D-CONC-1): a plugin's methods may call
// core concurrently for one command (D-PROTO-9); every call finds the command's one set of locks on its context,
// each deployment's file lock is taken once however many calls name it, and every lock is free after the calls
// release it.
func TestOneCommandTakesItsDeploymentLockOnceUnderConcurrentCalls(t *testing.T) {
	aStateRoot(t)
	const calls = 16
	identities := []spec.Ref{"app", "web"}
	ctx := withDeploymentLocks(context.Background())
	var wg sync.WaitGroup
	releases := make([]func() error, calls)
	errs := make([]error, calls)
	for i := range calls {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, releases[i], errs[i] = holdDeployment(ctx, identities[i%len(identities)])
		}(i)
	}
	wg.Wait()
	for i := range calls {
		if errs[i] != nil {
			t.Fatalf("concurrent hold %d: %v", i, errs[i])
		}
	}
	for _, identity := range identities {
		if again, err := lockDeployment(identity); err == nil {
			_ = again()
			t.Errorf("the command holds no lock of %s after its concurrent calls", identity)
		}
	}
	for _, release := range releases {
		if err := release(); err != nil {
			t.Errorf("release: %v", err)
		}
	}
	for _, identity := range identities {
		next, err := lockDeployment(identity)
		if err != nil {
			t.Fatalf("after the command ends, %s: %v", identity, err)
		}
		_ = next()
	}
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

// TestAVolumeLockIsWaitedFor (D-VOL-4, D-LAW-5): while one command holds the lock of a volume, another one that
// mounts it waits and then has it; a command that mutates the volume fails at once.
func TestAVolumeLockIsWaitedFor(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	first, err := awaitNode("shared")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockDeployment("shared"); err == nil {
		t.Fatal("a command that mutates the volume got the lock that another one holds")
	}
	host := &stageHost{ctx: withDeploymentLocks(t.Context())}
	got := make(chan error, 1)
	go func() {
		release, err := host.Await("shared")
		if err == nil {
			err = release()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("the second mount did not wait: %v", err)
	case <-time.After(500 * time.Millisecond): // a command that does not wait has failed long before
	}
	if err := first(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

// TestAWaitForOneLockLeavesTheOthers: while a command waits for a volume's lock, its calls still take and release
// other locks, so it never keeps a lock another command needs behind its own wait (D-LAW-5).
func TestAWaitForOneLockLeavesTheOthers(t *testing.T) {
	aStateRoot(t)
	other, err := awaitNode("shared")
	if err != nil {
		t.Fatal(err)
	}
	ctx := withDeploymentLocks(context.Background())
	entered := make(chan struct{})
	waited := make(chan error, 1)
	go func() {
		_, release, err := holdNode(ctx, "shared", func(id spec.Ref) (func() error, error) {
			close(entered)
			return awaitNode(id)
		})
		if err == nil {
			err = release()
		}
		waited <- err
	}()
	<-entered
	beside := make(chan error, 1)
	go func() {
		_, release, err := holdDeployment(ctx, "app")
		if err == nil {
			err = release()
		}
		beside <- err
	}()
	select {
	case err := <-beside:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the wait for one lock holds up every other lock of the command")
	}
	if err := other(); err != nil {
		t.Fatal(err)
	}
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
}

// TestTwoRealizationsOfOneVolumeTakeTurns (D-VOL-4): one command may realize two deployments that mount one volume
// at once (D-FLOW-1); the second waits until the first releases the volume.
func TestTwoRealizationsOfOneVolumeTakeTurns(t *testing.T) {
	aStateRoot(t)
	synctest.Test(t, func(t *testing.T) {
		host := &stageHost{ctx: withDeploymentLocks(t.Context())}
		first, err := host.Await("shared")
		if err != nil {
			t.Fatal(err)
		}
		var second func() error
		var secondErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			second, secondErr = host.Await("shared")
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Error("the second realization did not wait for the first")
		default:
		}
		if err := first(); err != nil {
			t.Fatal(err)
		}
		<-done
		if secondErr != nil {
			t.Fatal(secondErr)
		}
		if err := second(); err != nil {
			t.Fatal(err)
		}
	})
}

// TestAFailedTakeFailsItsWaiter: a call that waits for another call's take gets its failure, and the lock can be
// taken afterwards (D-LAW-5).
func TestAFailedTakeFailsItsWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := withDeploymentLocks(t.Context())
		failed := errors.New("no lock")
		fail := make(chan struct{})
		errs := make(chan error, 2)
		take := func(spec.Ref) (func() error, error) {
			<-fail
			return nil, failed
		}
		for range 2 {
			go func() {
				_, _, err := holdNode(ctx, "web", take)
				errs <- err
			}()
			synctest.Wait()
		}
		close(fail)
		for range 2 {
			if err := <-errs; !errors.Is(err, failed) {
				t.Errorf("a caller of the failed take got %v", err)
			}
		}
		_, release, err := holdNode(ctx, "web", func(spec.Ref) (func() error, error) {
			return func() error { return nil }, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
	})
}
