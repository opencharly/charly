// Package repository gives core the files of a repository at a tag or a rev (D-REF-11). It keeps both in the
// content store (D-STORE-3): the rev a tag resolved to, and the files of a rev. What the store has is never
// asked for again, except on a refresh (D-STORE-5).
package repository

import (
	"bytes"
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
	"time"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/calver"
	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/storeroot"
)

const (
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
	known map[Reference]func() (Files, error)
}

// Open answers from the content store. With refresh, a tag that is no CalVer tag is asked for
// again, and what is damaged in the store is fetched again.
func Open(refresh bool) (*Repositories, error) {
	store, err := storekit.Open()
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
		url:   func(repo string) string { return "https://" + repo + ".git" },
		known: map[Reference]func() (Files, error){},
	}, nil
}

// At is the repository at a tag or a rev.
func (r *Repositories) At(ref Reference) (Files, error) {
	r.mu.Lock()
	answer, ok := r.known[ref]
	if !ok {
		answer = sync.OnceValues(func() (Files, error) {
			files, err := r.find(ref)
			if errors.Is(err, storekit.ErrDamaged) {
				err = fmt.Errorf("%w; --refresh fetches it again", err)
			}
			if err != nil {
				return Files{}, fmt.Errorf("%s:%s: %w", ref.Repo, ref.At, err)
			}
			return files, nil
		})
		r.known[ref] = answer
	}
	r.mu.Unlock()
	return answer()
}

// Prepare gets several references at the same time. At then answers each one, an error included.
func (r *Repositories) Prepare(refs []Reference) {
	var all sync.WaitGroup
	free := make(chan struct{}, hostsAtOnce)
	for _, ref := range refs {
		all.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			_, _ = r.At(ref) // At keeps the error for the caller that needs the reference
		})
	}
	all.Wait()
}

func (r *Repositories) find(ref Reference) (Files, error) {
	rev, err := r.resolve(ref)
	if err != nil {
		return Files{}, err
	}
	tree, err := r.files(ref.Repo, rev)
	if err != nil {
		return Files{}, err
	}
	dir, err := r.view(ref.Repo, tree)
	return Files{Dir: dir, Rev: rev}, err
}

// resolve is the rev of a tag. Only a tag the store does not have, or one a refresh asks for, reaches the host. A
// refresh asks for a release only when its stored rev is damaged: then the store no longer says what it is.
func (r *Repositories) resolve(ref Reference) (string, error) {
	if revForm.MatchString(ref.At) {
		return ref.At, nil
	}
	key := "repository/" + ref.Repo + ":" + ref.At
	rev, ok, err := r.stored(key)
	if err != nil && (!r.refresh || !errors.Is(err, storekit.ErrDamaged)) {
		return "", err
	}
	if ok && (!r.refresh || isRelease(ref.At)) {
		return rev, nil
	}
	rev, err = askHost(r.url(ref.Repo), ref.At)
	if err != nil {
		return "", err
	}
	written, err := r.store.Writing()
	if err != nil {
		return "", err
	}
	defer func() { _ = written() }()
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

// stored is the rev an entry has. A refresh in another process may have replaced the entry, and a sweep may have taken
// its rev, between the two reads. So a rev that is damaged or lost is read once more while no sweep runs.
func (r *Repositories) stored(key string) (rev string, ok bool, err error) {
	read := func() (string, bool, error) {
		entry, ok, err := r.store.LookupEntry(key)
		if err != nil || !ok {
			return "", false, err
		}
		content, err := r.store.ReadBlob(entry.Payload)
		return string(content), err == nil, err
	}
	rev, ok, err = read()
	if !errors.Is(err, storekit.ErrDamaged) {
		return rev, ok, err
	}
	written, err := r.store.Writing()
	if err != nil {
		return "", false, err
	}
	defer func() { _ = written() }()
	return read()
}

// askHost asks a repository's host which commit a tag is (D-REF-11).
func askHost(url, tag string) (string, error) {
	names := []string{"refs/tags/" + tag, "refs/heads/" + tag}
	switch {
	case tag == newest:
		names = []string{"refs/tags/v*"}
	case isRelease(tag):
		names = names[:1]
	}
	args := append(make([]string, 0, 2+2*len(names)), "ls-remote", url)
	for _, name := range names {
		args = append(args, name, name+"^{}")
	}
	out, err := git("", args...)
	if err != nil {
		return "", err
	}
	commits := map[string]string{} // an annotated tag is listed as itself and, with ^{}, as its commit
	release := ""
	for line := range strings.Lines(out) {
		commit, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		commits[name] = commit
		if t := strings.TrimPrefix(name, "refs/tags/"); isRelease(t) {
			release = max(release, t)
		}
	}
	if tag == newest {
		if release == "" {
			return "", errors.New("the repository has no release")
		}
		names = []string{"refs/tags/" + release}
	}
	for _, name := range names {
		for _, listed := range []string{name + "^{}", name} {
			if commits[listed] != "" {
				return commits[listed], nil
			}
		}
	}
	return "", errors.New("the repository has no such tag")
}

// files is the stored tree of a rev.
func (r *Repositories) files(repo, rev string) (string, error) {
	key := "repository/" + repo + "@" + rev
	entry, ok, err := r.store.LookupEntry(key)
	if ok && r.refresh { // a commit never changes, but its files may be damaged here
		ok, err = r.store.IntactTree(entry.Tree)
	}
	if err != nil && (!r.refresh || !errors.Is(err, storekit.ErrDamaged)) {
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
		if _, err := git(checkout, args...); err != nil {
			return "", err
		}
	}
	if err := removeGitData(checkout); err != nil {
		return "", err
	}
	written, err := r.store.Writing()
	if err != nil {
		return "", err
	}
	defer func() { _ = written() }()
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

// view is the directory with the files of a stored tree. Its name is that of the repository.
func (r *Repositories) view(repo, tree string) (string, error) {
	view := filepath.Join(r.views, strings.TrimPrefix(tree, "sha256:"), path.Base(repo))
	err := r.store.ViewTree(tree, view)
	if err != nil && !errors.Is(err, storekit.ErrDamaged) {
		if whole, checked := r.store.IntactTree(tree); checked == nil && !whole {
			err = fmt.Errorf("%w: %w", storekit.ErrDamaged, err)
		}
	}
	return view, err
}

// git runs git with the access the user's own configuration gives, and returns what it prints. It never asks
// for a password, because nobody would see the question. A host that stops sending ends it, a slow one does
// not. The files of a rev are the same on every machine, so line endings stay as they are stored.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{
		"-c", "core.autocrlf=false", "-c", "http.lowSpeedLimit=1", "-c", "http.lowSpeedTime=30",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(said.String()))
	}
	return string(out), nil
}
