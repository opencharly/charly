package repository

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/opencharly/charly/charly/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
)

const repo = "example.org/o/plugin-x"

// host is a directory with git repositories, in the place of a host on the network.
type host struct {
	t   *testing.T
	dir string
}

func newHost(t *testing.T) host {
	t.Helper()
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[user]\n\tname = t\n\temail = t@example.org\n[protocol \"file\"]\n\tallow = always\n[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	above := t.TempDir()
	t.Cleanup(func() { _ = storekit.RemoveView(above) }) // nobody can write into a view, so its removal needs this
	t.Setenv("CHARLY_CACHE_DIR", filepath.Join(above, "cache"))
	t.Setenv("CHARLY_CACHE_HOME", "")
	t.Setenv("CHARLY_REPO_CACHE", "")
	h := host{t, t.TempDir()}
	h.git(repo, "init", "--quiet")
	h.commit(repo, "first")
	return h
}

func (h host) git(repo string, args ...string) string {
	h.t.Helper()
	dir := filepath.Join(h.dir, repo+".git")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes the file `f` and returns the rev.
func (h host) commit(repo, content string) string {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, repo+".git", "f"), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.git(repo, "add", "--all")
	h.git(repo, "commit", "--quiet", "--message", content)
	return h.git(repo, "rev-parse", "HEAD")
}

// gone takes the host off the network.
func (h host) gone() {
	h.t.Helper()
	if err := os.Rename(h.dir, h.dir+"-gone"); err != nil {
		h.t.Fatal(err)
	}
}

// back returns the host to the network.
func (h host) back() {
	h.t.Helper()
	if err := os.Rename(h.dir+"-gone", h.dir); err != nil {
		h.t.Fatal(err)
	}
}

// run is what a new charly answers with.
func (h host) run(refresh bool) *Repositories {
	h.t.Helper()
	r, err := Open(refresh)
	if err != nil {
		h.t.Fatal(err)
	}
	r.url = func(repo string) string { return filepath.Join(h.dir, repo+".git") }
	return r
}

// want checks which rev and content a reference has.
func (h host) want(r *Repositories, at, rev, content string) Files {
	h.t.Helper()
	files, err := r.At(h.t.Context(), Reference{repo, at})
	if err != nil {
		h.t.Fatalf("%s: %v", at, err)
	}
	got, err := os.ReadFile(filepath.Join(files.Dir, "f"))
	if err != nil || files.Rev != rev || string(got) != content {
		h.t.Fatalf("%s is %q at %s, %v; want %q at %s", at, got, files.Rev, err, content, rev)
	}
	return files
}

func TestWhatTheStoreHasIsNotAskedForAgain(t *testing.T) {
	h := newHost(t)
	first := h.git(repo, "rev-parse", "HEAD")
	h.git(repo, "tag", "v2026.001.0001")
	for _, at := range []string{"main", "v2026.001.0001", first} {
		h.want(h.run(false), at, first, "first")
	}
	h.gone()
	for _, at := range []string{"main", "v2026.001.0001", first} {
		h.want(h.run(false), at, first, "first")
	}
	if err := storekit.RemoveView(h.run(false).views); err != nil {
		t.Fatal(err)
	}
	h.want(h.run(false), "main", first, "first")
}

func TestARefreshAsksAgain(t *testing.T) {
	h := newHost(t)
	first := h.git(repo, "rev-parse", "HEAD")
	h.git(repo, "tag", "v2026.001.0001")
	h.want(h.run(false), "main", first, "first")
	h.want(h.run(false), "v2026.001.0001", first, "first")
	second := h.commit(repo, "second")
	h.want(h.run(false), "main", first, "first")

	h.gone()
	if _, err := h.run(true).At(t.Context(), Reference{repo, "main"}); err == nil || !strings.Contains(err.Error(), repo+":main") {
		t.Errorf("a host that does not answer a refresh: %v; want an error that names the repository", err)
	}
	h.want(h.run(true), "v2026.001.0001", first, "first") // never asked for again
	h.want(h.run(true), first, first, "first")
	h.back()

	refreshed := h.run(true)
	h.want(refreshed, "main", second, "second")
	third := h.commit(repo, "third")
	h.want(refreshed, "main", second, "second") // one run sees one rev
	h.want(h.run(false), "main", second, "second")
	h.want(h.run(true), "main", third, "third")
}

// TestARefreshMendsWhatIsDamaged: each file the store has of a repository and of a tag, damaged and lost. A plain run
// that stops names the refresh.
func TestARefreshMendsWhatIsDamaged(t *testing.T) {
	const release = "v2026.001.0001"
	for how, damage := range map[string]func(path string) error{
		"damaged": func(path string) error {
			return errors.Join(os.Chmod(path, 0o600), os.WriteFile(path, []byte("damaged"), 0o600))
		},
		"lost": os.Remove,
	} {
		files, stopped := 1, 0
		for i := 0; i < files; i++ {
			h := newHost(t)
			first := h.git(repo, "rev-parse", "HEAD")
			h.git(repo, "tag", release)
			before := h.run(false)
			h.want(before, release, first, "first")
			live, err := before.store.ReachableBlobs()
			if err != nil {
				t.Fatal(err)
			}
			// By size, which each of them has to itself: the digests change with the time, and so would their order.
			bySize := map[int64]string{}
			for dgst := range live {
				path, err := before.store.BlobPath(dgst)
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				bySize[info.Size()] = path
			}
			if files = len(live); len(bySize) != files {
				t.Fatalf("two of %d files have one size", files)
			}
			path := bySize[slices.Sorted(maps.Keys(bySize))[i]]
			if err := errors.Join(damage(path), storekit.RemoveView(before.views)); err != nil {
				t.Fatal(err)
			}
			if _, err := h.run(false).At(t.Context(), Reference{repo, release}); err != nil {
				stopped++
				if !strings.Contains(err.Error(), "--refresh") {
					t.Errorf("%s, without a refresh: %v", how, err)
				}
			}
			h.want(h.run(true), release, first, "first")
			if live, err = before.store.ReachableBlobs(); err != nil {
				t.Fatal(err)
			}
			for dgst := range live {
				if ok, err := before.store.Intact(dgst); err != nil || !ok {
					t.Errorf("%s is %s after a refresh: %v", dgst, how, err)
				}
			}
			h.want(h.run(false), release, first, "first")
		}
		// Two entries, each with a manifest, a record and what it is: the rev of the tag, the list of the files.
		if stopped < 6 {
			t.Errorf("%d of %d %s files stopped a run, want at least 6", stopped, files, how)
		}
	}
}

// TestOnlyDamageIsMended: a refresh stops at anything else that is wrong with the store, and does not ask the host. A
// directory in the place of a file is no damage, for nobody can say what it is.
func TestOnlyDamageIsMended(t *testing.T) {
	const wrong = "is no file"
	for what, blob := range map[string]func(r *Repositories, rev string) (at, digest string, err error){
		"the rev of a tag": func(r *Repositories, _ string) (string, string, error) {
			entry, _, err := r.store.LookupEntry(storekit.KeyOf("repository", repo+":main"))
			return "main", entry.Payload, err
		},
		"the list of the files": func(r *Repositories, rev string) (string, string, error) {
			entry, _, err := r.store.LookupEntry(storekit.KeyOf("repository", repo+"@"+rev))
			return rev, entry.Tree, err
		},
	} {
		h := newHost(t)
		rev := h.git(repo, "rev-parse", "HEAD")
		r := h.run(false)
		h.want(r, "main", rev, "first")
		at, digest, err := blob(r, rev)
		if err != nil {
			t.Fatal(err)
		}
		path, err := r.store.BlobPath(digest)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.Remove(path), os.Mkdir(path, 0o700)); err != nil {
			t.Fatal(err)
		}
		h.gone()
		if _, err := h.run(true).At(t.Context(), Reference{repo, at}); err == nil || !strings.Contains(err.Error(), wrong) {
			t.Errorf("%s: %v, want one that says %q", what, err, wrong)
		}
	}
}

// TestAViewThatCannotBeMadeIsNoDamage: the files are whole, so a refresh would not help.
func TestAViewThatCannotBeMadeIsNoDamage(t *testing.T) {
	h := newHost(t)
	r := h.run(false)
	h.want(r, "main", h.git(repo, "rev-parse", "HEAD"), "first")
	if err := errors.Join(storekit.RemoveView(r.views), os.WriteFile(r.views, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.run(false).At(t.Context(), Reference{repo, "main"}); err == nil || errors.Is(err, storekit.ErrDamaged) || strings.Contains(err.Error(), "--refresh") {
		t.Errorf("a view that cannot be made: %v", err)
	}
}

// TestAReplacedRevIsNoDamage: a refresh replaces the rev of a tag, a sweep takes the one before, and a reader that comes
// in between still finds a rev.
func TestAReplacedRevIsNoDamage(t *testing.T) {
	r := newHost(t).run(false)
	put := func(n int) string {
		written, err := r.store.Writing()
		if err != nil {
			t.Fatal(err)
		}
		rev, err := r.store.PutBlob(fmt.Appendf(nil, "%040d", n))
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.store.PutEntry(storekit.Entry{Key: "tag", MediaType: mediaTypeRev, Payload: rev})
		if err := errors.Join(err, written()); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	before := put(0)
	var read sync.WaitGroup
	end := make(chan struct{})
	for range 8 {
		read.Go(func() {
			for {
				select {
				case <-end:
					return
				default:
				}
				if rev, ok, err := r.stored("tag"); err != nil || !ok || len(rev) != 40 {
					t.Errorf("%q, %t, %v", rev, ok, err)
					return
				}
			}
		})
	}
	for n := range 300 {
		now := put(n + 1)
		if err := r.store.RemoveBlob(before); err != nil {
			t.Error(err)
			break
		}
		before = now
	}
	close(end)
	read.Wait()
}

func TestATagIsWhatTheDesignSays(t *testing.T) {
	h := newHost(t)
	first := h.git(repo, "rev-parse", "HEAD")
	h.git(repo, "tag", "both")
	h.git(repo, "tag", "--annotate", "--message", "m", "v2026.009.0001")
	second := h.commit(repo, "second")
	h.git(repo, "branch", "both")
	h.git(repo, "tag", "v2026.010.0001")
	h.git(repo, "tag", "v1.0.0")
	h.git(repo, "tag", "vault")
	h.git(repo, "branch", "v2026.300.0001")
	r := h.run(false)
	h.want(r, "both", first, "first")
	h.want(r, "v2026.009.0001", first, "first") // an annotated tag is the commit it names
	h.want(r, "latest", second, "second")
	h.git(repo, "config", "--global", "url."+h.dir+"/.insteadOf", "https://")
	if release, err := NewestRelease(t.Context(), repo); err != nil || release != "v2026.010.0001" {
		t.Errorf("the newest release is %q, %v", release, err)
	}
	h.git(repo, "tag", "v2026.010.0002")
	if release, err := NewestRelease(t.Context(), repo); err != nil || release != "v2026.010.0002" {
		t.Errorf("after one more release: %q, %v", release, err)
	}
	for _, at := range []string{"v2026.300.0001", "none", "ma"} {
		if files, err := r.At(t.Context(), Reference{repo, at}); err == nil {
			t.Errorf("%s is %+v, want an error", at, files)
		}
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if release, err := NewestRelease(ended, repo); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that has ended still asks: %q, %v", release, err)
	}
	h.git(repo, "tag", "--delete", "v2026.009.0001", "v2026.010.0001", "v2026.010.0002")
	if _, err := h.run(true).At(t.Context(), Reference{repo, "latest"}); err == nil {
		t.Error("a repository without a release has a newest one")
	}
	if release, err := NewestRelease(t.Context(), repo); !errors.Is(err, ErrNoRelease) {
		t.Errorf("without a release: %q, %v", release, err)
	}
}

// TestAQuestionEndsWithItsRequest: also while the host is silent, which the program git asks it with waits for.
func TestAQuestionEndsWithItsRequest(t *testing.T) {
	host, err := net.Listen("tcp", "127.0.0.1:0") // it never answers
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	ctx, end := context.WithTimeout(t.Context(), time.Second)
	defer end()
	start := time.Now()
	if _, _, err := newestOf(ctx, "http://"+host.Addr().String()+"/acme/shop"); err == nil {
		t.Error("a silent host has a newest release")
	}
	if took := time.Since(start); took > 15*time.Second { // git itself gives up after 30
		t.Errorf("the question went on for %s", took)
	}
}

// TestAGitThatEndedWellIsBelieved: a program it started may go on and hold its output open, as a shared ssh connection does.
func TestAGitThatEndedWellIsBelieved(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nsleep 5 &\necho done\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	before := gitGrace
	t.Cleanup(func() { gitGrace = before })
	gitGrace = time.Second
	if out, err := git(t.Context(), "", "ls-remote"); out != "done\n" || err != nil {
		t.Errorf("git said %q, %v", out, err)
	}
}

// TestNobodyIsAskedOnTheTerminal: git is told not to, and it and what it starts have none, being in a session of
// their own.
func TestNobodyIsAskedOnTheTerminal(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nread -r pid name state parent group session terminal rest </proc/$$/stat\n" +
		"echo $GIT_TERMINAL_PROMPT $((session - $$)) $((group - $$)) $terminal\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	if out, err := git(t.Context(), "", "ls-remote"); out != "0 0 0 0\n" || err != nil {
		t.Errorf("git runs with %q, %v", out, err)
	}
}

// TestNothingOfAGitIsLeft (D-PROTO-8): a request that ends takes the programs git started with it.
func TestNothingOfAGitIsLeft(t *testing.T) {
	bin := t.TempDir()
	started := filepath.Join(bin, "started") // a read of it waits for what git writes
	if err := syscall.Mkfifo(started, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nsleep 300 &\necho $! > '" + started + "'\nwait\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, end := context.WithCancel(t.Context())
	defer end()
	over := make(chan error)
	go func() {
		_, err := git(ctx, "", "ls-remote")
		over <- err
	}()
	helper, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	end()
	if err := <-over; err == nil {
		t.Error("a git that was stopped answers")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(helper)))
	if err != nil {
		t.Fatal(err)
	}
	if state, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil && !strings.Contains(string(state), ") Z ") {
		t.Errorf("the program git started still runs: %s", state)
	}
}

// TestOnlyTheExactFormIsCalVer: a name that only resembles a CalVer tag is a tag or a branch like any other.
func TestOnlyTheExactFormIsCalVer(t *testing.T) {
	h := newHost(t)
	first := h.git(repo, "rev-parse", "HEAD")
	h.git(repo, "checkout", "--quiet", "-b", "v2026.45.830")
	h.want(h.run(false), "v2026.45.830", first, "first")
	second := h.commit(repo, "second")
	h.want(h.run(true), "v2026.45.830", second, "second")
}

func TestTheEntryOfATagSaysWhenItWasAsked(t *testing.T) {
	h := newHost(t)
	r := h.run(false)
	h.want(r, "main", h.git(repo, "rev-parse", "HEAD"), "first")
	entry, ok, err := r.store.LookupEntry(storekit.KeyOf("repository", repo+":main"))
	if err != nil || !ok {
		t.Fatalf("the entry of the tag: %t, %v", ok, err)
	}
	if name := entry.Annotations[storekit.AnnotationRefName]; name != repo+":main" {
		t.Errorf("the entry is of %q", name)
	}
	at, err := time.Parse(time.RFC3339, entry.Annotations[storekit.AnnotationCreated])
	if err != nil || time.Since(at) > time.Hour {
		t.Errorf("asked at %v, %v; want a moment ago", at, err)
	}
}

// The key of an entry is a digest, so only its record can tell a reader of the store what it holds.
func TestTheEntryOfTheFilesNamesThem(t *testing.T) {
	h := newHost(t)
	rev := h.git(repo, "rev-parse", "HEAD")
	r := h.run(false)
	h.want(r, "main", rev, "first")
	entry, ok, err := r.store.LookupEntry(storekit.KeyOf("repository", repo+"@"+rev))
	if err != nil || !ok {
		t.Fatalf("the entry of the files: %t, %v", ok, err)
	}
	if name := entry.Annotations[storekit.AnnotationRefName]; name != repo+"@"+rev {
		t.Errorf("the entry is of %q", name)
	}
}

func TestSubmodulesAndLinksComeAlong(t *testing.T) {
	h := newHost(t)
	h.git("example.org/o/lib", "init", "--quiet")
	h.commit("example.org/o/lib", "of the library")
	h.git(repo, "submodule", "--quiet", "add", "../lib.git", "lib")
	if err := os.Symlink("lib/f", filepath.Join(h.dir, repo+".git", "link")); err != nil {
		t.Fatal(err)
	}
	rev := h.commit(repo, "with a submodule")
	files := h.want(h.run(false), "main", rev, "with a submodule")
	if got, err := os.ReadFile(filepath.Join(files.Dir, "link")); err != nil || string(got) != "of the library" {
		t.Errorf("the link to the file of the submodule has %q, %v", got, err)
	}
	for _, git := range []string{".git", "lib/.git"} {
		if _, err := os.Lstat(filepath.Join(files.Dir, git)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v, want none", git, err)
		}
	}
	if name := filepath.Base(files.Dir); name != "plugin-x" {
		t.Errorf("the directory is named %s", name)
	}
}

func TestManyAtOnceSeeWholeRepositories(t *testing.T) {
	h := newHost(t)
	first := h.git(repo, "rev-parse", "HEAD")
	var all sync.WaitGroup
	for range 8 {
		r := h.run(false)
		all.Go(func() {
			r.Prepare(t.Context(), []Reference{{repo, "main"}, {repo, first}, {repo, "none"}})
			for _, at := range []string{"main", first} {
				files, err := r.At(t.Context(), Reference{repo, at})
				if err != nil {
					t.Error(err)
					continue
				}
				if got, err := os.ReadFile(filepath.Join(files.Dir, "f")); err != nil || string(got) != "first" {
					t.Errorf("%s has %q, %v", at, got, err)
				}
			}
			if _, err := r.At(t.Context(), Reference{repo, "none"}); err == nil {
				t.Error("the error of a prepared reference is lost")
			}
		})
	}
	all.Wait()
	left, err := filepath.Glob(filepath.Join(h.run(false).views, "*", ".next-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

func TestTheViewsStandWhereTheUserSays(t *testing.T) {
	h := newHost(t)
	there := filepath.Join(filepath.Dir(os.Getenv("CHARLY_CACHE_DIR")), "there")
	t.Setenv("CHARLY_REPO_CACHE", there)
	files := h.want(h.run(false), "main", h.git(repo, "rev-parse", "HEAD"), "first")
	if !strings.HasPrefix(files.Dir, there+string(filepath.Separator)) {
		t.Errorf("the view is %s, want it below %s", files.Dir, there)
	}
}

func TestASweepTakesNoRepository(t *testing.T) {
	h := newHost(t)
	stop := sweeptest.Start(t, h.run(false).store)
	for n := range 12 {
		content := fmt.Sprint("content ", n)
		h.want(h.run(true), "main", h.commit(repo, content), content)
	}
	// Many revs at once wait for each other with their content stored and the entry still to come, so the sweep meets one.
	revs := map[string]string{}
	for n := range 40 {
		tag := fmt.Sprint("t", n)
		revs[tag] = h.commit(repo, tag)
		h.git(repo, "tag", tag)
	}
	r := h.run(false)
	var all sync.WaitGroup
	for tag, rev := range revs {
		all.Go(func() {
			if got, err := r.resolve(t.Context(), Reference{repo, tag}); err != nil || got != rev {
				t.Errorf("%s: %s, %v, want %s", tag, got, err, rev)
			}
		})
	}
	all.Wait()
	stop()
}

// TestTwoRevsStandBesideEachOther: a project and its plugin may use two revs of one repository in the same run.
func TestTwoRevsStandBesideEachOther(t *testing.T) {
	h := newHost(t)
	first := h.git(repo, "rev-parse", "HEAD")
	second := h.commit(repo, "second")
	r := h.run(false)
	one := h.want(r, first, first, "first")
	h.want(r, second, second, "second")
	if got, err := os.ReadFile(filepath.Join(one.Dir, "f")); err != nil || string(got) != "first" {
		t.Errorf("the files of the first rev after the second was asked for: %q, %v", got, err)
	}
}

// TestAFetchEndsWithTheCallThatAskedForIt (D-PROTO-8): and one that waits for the same reference, or asks later, gets it.
func TestAFetchEndsWithTheCallThatAskedForIt(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	h := newHost(t)
	r := h.run(false)
	there := r.url
	reached := make(chan struct{})
	var once sync.Once
	r.url = func(repo string) string {
		out := there(repo)
		once.Do(func() { out = "http://" + silent.Addr().String() + "/acme/shop"; close(reached) })
		return out
	}
	ctx, end := context.WithCancel(t.Context())
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := r.At(ctx, Reference{repo, "main"}); first <- err }()
	<-reached
	go func() { _, err := r.At(t.Context(), Reference{repo, "main"}); second <- err }()
	late, over := context.WithCancel(t.Context())
	over()
	if _, err := r.At(late, Reference{repo, "main"}); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that is over waits for the fetch of another: %v", err)
	}
	end()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("the fetch of a call that ended: %v", err)
	}
	if err := <-second; err != nil {
		t.Errorf("the call that waited beside it: %v", err)
	}
	if _, err := r.At(t.Context(), Reference{repo, "main"}); err != nil {
		t.Errorf("a later call: %v", err)
	}
}

// TestAWaitingCallEndsForItsOwnReason: also when the call it waited beside ended before it.
func TestAWaitingCallEndsForItsOwnReason(t *testing.T) {
	r := newHost(t).run(false)
	ended := &answer{done: make(chan struct{}), ended: true}
	close(ended.done)
	r.known[Reference{repo, "main"}] = ended
	ctx, end := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer end()
	for range 100 { // both have ended, and either may be seen first
		if _, err := r.At(ctx, Reference{repo, "main"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("it ended with %v", err)
		}
	}
}
