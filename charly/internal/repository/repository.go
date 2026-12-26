// Package repository gives core the files of a repository at a tag or a rev (D-REF-11). It keeps both in the
// content store (D-STORE-3): the rev a tag resolved to, and the files of a rev. What the store has is never
// asked for again, except on a refresh (D-STORE-5).
package repository

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/calver"
	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/storeroot"
)

const (
	storeName      = "repository"
	mediaTypeRev   = "application/vnd.opencharly.rev.v1"
	mediaTypeFiles = "application/vnd.opencharly.repository.v1"
	newest         = "latest"
	// hostsAtOnce bounds how many repositories are fetched at the same time.
	hostsAtOnce = 8
)

var revForm = regexp.MustCompile(`^[0-9a-f]{40}$`)

// isRelease says whether a tag has the CalVer form, which orders by its text.
func isRelease(tag string) bool {
	version, ok := strings.CutPrefix(tag, "v")
	if ok {
		_, ok = calver.ParseCalVer(version)
	}
	return ok
}

// Files is where the files of a repository stand, read-only, and the rev they are.
type Files struct {
	Dir string
	Rev string
}

// Reference names a repository, as host/owner/name, at a tag or a rev.
type Reference struct{ Repo, At string }

// Repositories answers references. It answers each one once, so all of a run sees the same rev.
type Repositories struct {
	store   *storekit.Store
	views   string
	refresh bool
	url     func(repo string) string

	mu    sync.Mutex
	known map[Reference]*answer
}

// answer is what became of a reference, once done is closed.
type answer struct {
	done  chan struct{}
	files Files
	err   error
	ended bool // the call that asked was over before there was an answer
}

// Open answers from the content store. With refresh, a tag that is no CalVer tag is asked for again.
func Open(refresh bool) (*Repositories, error) {
	store, err := storekit.OpenStore(storeName)
	if err != nil {
		return nil, err
	}
	views := os.Getenv("CHARLY_REPO_CACHE") // names this directory verbatim (D-STORE-1)
	if views == "" {
		cache, err := storeroot.Dir(storeroot.RootCache)
		if err != nil {
			return nil, err
		}
		views = filepath.Join(cache, "repos")
	}
	return &Repositories{
		store: store, views: views, refresh: refresh,
		url:   hostURL,
		known: map[Reference]*answer{},
	}, nil
}

// At is the repository at a tag or a rev. It ends with ctx, and what was not found out by then is found out for the
// next one that asks.
func (r *Repositories) At(ctx context.Context, ref Reference) (Files, error) {
	for {
		r.mu.Lock()
		a, asked := r.known[ref]
		if !asked {
			a = &answer{done: make(chan struct{})}
			r.known[ref] = a
		}
		r.mu.Unlock()
		if !asked {
			r.ask(ctx, ref, a)
		}
		select {
		case <-a.done:
			if !a.ended {
				return a.files, a.err
			}
		case <-ctx.Done():
		}
		if err := ctx.Err(); err != nil {
			return Files{}, fmt.Errorf("%s:%s: %w", ref.Repo, ref.At, err)
		}
	}
}

// ask finds the answer to a reference. One that ctx cut short is not kept.
func (r *Repositories) ask(ctx context.Context, ref Reference, a *answer) {
	defer close(a.done)
	files, err := r.find(ctx, ref)
	if err == nil {
		a.files = files
		return
	}
	if ctx.Err() != nil {
		a.ended = true
		r.mu.Lock()
		delete(r.known, ref)
		r.mu.Unlock()
		return
	}
	a.err = fmt.Errorf("%s:%s: %w", ref.Repo, ref.At, err)
}

// Prepare gets several references at the same time. At then answers each one, an error included.
func (r *Repositories) Prepare(ctx context.Context, refs []Reference) {
	var all sync.WaitGroup
	free := make(chan struct{}, hostsAtOnce)
	for _, ref := range refs {
		all.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			_, _ = r.At(ctx, ref) // At keeps the error for the caller that needs the reference
		})
	}
	all.Wait()
}

func (r *Repositories) find(ctx context.Context, ref Reference) (Files, error) {
	rev, err := r.resolve(ctx, ref)
	if err != nil {
		return Files{}, err
	}
	tree, err := r.files(ctx, ref.Repo, rev)
	if err != nil {
		return Files{}, err
	}
	dir, err := r.view(ref.Repo, tree)
	return Files{Dir: dir, Rev: rev}, err
}

// resolve is the rev of a tag. Only a tag the store does not have, or one a refresh asks for, reaches the host.
func (r *Repositories) resolve(ctx context.Context, ref Reference) (string, error) {
	if revForm.MatchString(ref.At) {
		return ref.At, nil
	}
	key := "tag " + ref.Repo + ":" + ref.At
	entry, ok, err := r.store.LookupEntry(key)
	if err != nil {
		return "", err
	}
	if ok && (!r.refresh || isRelease(ref.At)) {
		rev, err := r.store.ReadBlob(entry.Payload)
		return string(rev), err
	}
	rev, err := askHost(ctx, r.url(ref.Repo), ref.At)
	if err != nil {
		return "", err
	}
	payload, err := r.store.PutBlob([]byte(rev))
	if err != nil {
		return "", err
	}
	_, err = r.store.PutEntry(storekit.Entry{
		Key: key, MediaType: mediaTypeRev, Payload: payload,
		Annotations: map[string]string{storekit.AnnotationCreated: time.Now().UTC().Format(time.RFC3339)},
	})
	return rev, err
}

// hostURL is where the host of a repository answers for it.
func hostURL(repo string) string { return "https://" + repo + ".git" }

// ErrNoRelease says that a repository has no tag of the CalVer form.
var ErrNoRelease = errors.New("the repository has no release")

// NewestRelease asks the host of a repository, named as host/owner/name, for its newest release. The content
// store has no part in it (D-PROTO-18).
func NewestRelease(ctx context.Context, repo string) (string, error) {
	release, _, err := newestOf(ctx, hostURL(repo))
	return release, err
}

// newestOf is the newest release a host lists, and the commit it is.
func newestOf(ctx context.Context, url string) (release, commit string, err error) {
	commits, err := listed(ctx, url, "refs/tags/v*")
	if err != nil {
		return "", "", err
	}
	for name := range commits {
		if t := strings.TrimPrefix(name, "refs/tags/"); isRelease(t) {
			release = max(release, t)
		}
	}
	if release == "" {
		return "", "", ErrNoRelease
	}
	return release, commits["refs/tags/"+release], nil
}

// askHost asks a repository's host which commit a tag is (D-REF-11).
func askHost(ctx context.Context, url, tag string) (string, error) {
	if tag == newest {
		_, commit, err := newestOf(ctx, url)
		return commit, err
	}
	names := []string{"refs/tags/" + tag, "refs/heads/" + tag}
	if isRelease(tag) {
		names = names[:1]
	}
	commits, err := listed(ctx, url, names...)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if commits[name] != "" {
			return commits[name], nil
		}
	}
	return "", errors.New("the repository has no such tag")
}

// listed is the commit of each name a host has of those that are asked for.
func listed(ctx context.Context, url string, names ...string) (map[string]string, error) {
	args := append(make([]string, 0, 2+2*len(names)), "ls-remote", url)
	for _, name := range names {
		args = append(args, name, name+"^{}")
	}
	out, err := git(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	commits := map[string]string{}
	for line := range strings.Lines(out) {
		// An annotated tag is listed as itself and then, with ^{}, as its commit.
		commit, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		commits[strings.TrimSuffix(name, "^{}")] = commit
	}
	return commits, nil
}

// files is the stored tree of a rev.
func (r *Repositories) files(ctx context.Context, repo, rev string) (string, error) {
	key := "repository " + repo + "@" + rev
	entry, ok, err := r.store.LookupEntry(key)
	if err != nil {
		return "", err
	}
	if ok {
		return entry.Tree, nil
	}
	checkout, release, err := proc.MkdirTempHeld("", "charly-repository-")
	if err != nil {
		return "", err
	}
	defer release()
	defer func() {
		_ = os.RemoveAll(checkout)
		proc.UnregisterTempCleanup(checkout)
	}()
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"remote", "add", "origin", r.url(repo)}, // a submodule can name its repository relative to this one
		{"fetch", "--quiet", "--depth=1", "origin", rev},
		{"checkout", "--quiet", "FETCH_HEAD"},
		{"submodule", "--quiet", "update", "--init", "--recursive", "--depth=1"},
	} {
		if _, err := git(ctx, checkout, args...); err != nil {
			return "", err
		}
	}
	if err := removeGitData(checkout); err != nil {
		return "", err
	}
	tree, err := r.store.PutTree(checkout, mediaTypeFiles)
	if err != nil {
		return "", err
	}
	_, err = r.store.PutEntry(storekit.Entry{Key: key, MediaType: mediaTypeFiles, Tree: tree})
	return tree, err
}

// removeGitData leaves the files of the repository and of its submodules.
func removeGitData(checkout string) error {
	return filepath.WalkDir(checkout, func(at string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != ".git" {
			return err
		}
		if err := os.RemoveAll(at); err != nil {
			return err
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
}

// view is the directory with the files of a stored tree. Its name is that of the repository, and it is there
// as a whole or not at all.
func (r *Repositories) view(repo, tree string) (string, error) {
	above := filepath.Join(r.views, strings.TrimPrefix(tree, "sha256:"))
	view := filepath.Join(above, path.Base(repo))
	if _, err := os.Stat(view); !errors.Is(err, fs.ErrNotExist) {
		return view, err
	}
	if err := os.MkdirAll(above, 0o755); err != nil {
		return "", err
	}
	next, err := os.MkdirTemp(above, ".next-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(next) }()
	if err := r.store.MaterializeTree(tree, next); err != nil {
		return "", err
	}
	if err := os.Chmod(next, 0o755); err != nil {
		return "", err
	}
	// Another charly may have made the same view in the meantime.
	if err := os.Rename(next, view); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	return view, nil
}

// gitGrace is the time git and the programs it started have to stop when the request is over (D-PROTO-8). The output of
// a git that has ended is waited for as long: a program it started can go on without it and hold the output open. A
// test shortens it.
var gitGrace = proc.CallGrace

// git runs git with the access the user's own configuration gives, and returns what it prints. Neither
// it nor a program it starts asks for anything on the terminal: charly runs several at once, and nobody could tell
// which one asks. A host that stops sending ends it, a slow one does
// not. The files of a rev are the same on every machine, so line endings stay as they are stored.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-c", "core.autocrlf=false", "-c", "http.lowSpeedLimit=1", "-c", "http.lowSpeedTime=30",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var said bytes.Buffer
	cmd.Stderr = &said
	stop := proc.Bind(cmd, gitGrace)
	// A session of its own has no terminal, so a program that would ask there fails at once. In a group of its own
	// alone the kernel would stop it, for as long as charly runs. The leader of a session leads its group too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := stop.Output()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		err = nil // git itself ended well, and has written all it had to say
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(said.String()))
	}
	return string(out), nil
}
