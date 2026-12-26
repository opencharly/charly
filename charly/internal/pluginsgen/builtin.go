package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/opencharly/charly/charly/internal/repository"
)

// builtinDir holds, per built-in plugin, the files the binary carries of it: its repository document,
// its candy and its CUE module, as they stand in its repository at the rev it is built from (D-CORE-4).
const builtinDir = "charly/builtin"

// goTag is the Go tag of a CalVer release: v0.<year><day of year>.<hour and minute, no leading zero>.
var goTag = regexp.MustCompile(`^v0\.(\d{4})(\d{3})\.(\d{1,4})$`)

// goCommit is the version Go gives a commit that has no tag.
var goCommit = regexp.MustCompile(`[-.]\d{14}-[0-9a-f]{12}$`)

// calVerOf returns the CalVer tag a module version was released as, or an empty string for a commit without a tag.
// A release candidate is built from such commits.
func calVerOf(version string) (string, error) {
	m := goTag.FindStringSubmatch(version)
	if m == nil && goCommit.MatchString(version) {
		return "", nil
	}
	if m == nil {
		return "", fmt.Errorf("%s is neither a CalVer release nor a commit: a built-in plugin is built from one of them", version)
	}
	return fmt.Sprintf("v%s.%s.%04s", m[1], m[2], m[3]), nil
}

// replaceBuiltins makes dir hold what the binary carries of the built-in plugins named, and nothing else. When one
// of them cannot be read, dir stays as it is.
func replaceBuiltins(root, dir string, names []string) (map[string]string, error) {
	beside, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+"-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(beside) }()
	written := filepath.Join(beside, "new")
	if err := errors.Join(os.Mkdir(written, 0o755), os.Chmod(written, 0o755)); err != nil { // whatever the umask
		return nil, err
	}
	entries, err := writeBuiltins(root, written, names)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return entries, os.RemoveAll(dir)
	}
	return entries, replaceDir(dir, written, filepath.Join(beside, "old"))
}

// replaceDir puts the directory written in the place of dir, which moves to old. When that fails, dir is back.
func replaceDir(dir, written, old string) error {
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(written, dir); err != nil {
		return errors.Join(err, os.Rename(old, dir))
	}
	return nil
}

// writeBuiltins writes to dir the files the binary carries of the built-in plugins named, from their
// repositories at the versions charly/go.mod requires, and returns each plugin's entry as Go source.
func writeBuiltins(root, dir string, names []string) (map[string]string, error) {
	entries := map[string]string{}
	for _, name := range names {
		entry, err := writeBuiltin(root, dir, name)
		if err != nil {
			return nil, fmt.Errorf("built-in plugin %s: %w", name, err)
		}
		entries[name] = entry
	}
	return entries, nil
}

func writeBuiltin(root, dir, name string) (string, error) {
	repo := repositoryOf(name)
	version, err := moduleVersion(filepath.Join(root, "charly", "go.mod"), repo)
	if err != nil {
		return "", err
	}
	tag, err := calVerOf(version)
	if err != nil {
		return "", err
	}
	m, err := downloadModule(root, repo, version)
	if err != nil {
		return "", err
	}
	if m.Origin.Hash == "" {
		return "", fmt.Errorf("the module proxy names no commit for %s@%s", repo, version)
	}
	at := cmp.Or(tag, m.Origin.Hash)
	known, err := repository.Open(false)
	if err != nil {
		return "", err
	}
	files, err := known.At(context.Background(), repository.Reference{Repo: repo, At: at})
	if err != nil {
		return "", err
	}
	if files.Rev != m.Origin.Hash {
		return "", fmt.Errorf("%s is commit %q in the repository and %q in the module", at, files.Rev, m.Origin.Hash)
	}
	if err := copyCarried(files.Dir, filepath.Join(dir, name)); err != nil {
		return "", err
	}
	return fmt.Sprintf("builtinPlugin{Repo: %q, Rev: %q, Tag: %q, Tree: builtinTree(%q)}", repo, m.Origin.Hash, tag, name), nil
}

// copyCarried copies from a repository's tree what the binary carries: each charly.yml and each CUE
// file. The repository document has to be among them.
func copyCarried(from, to string) error {
	if _, err := os.Stat(filepath.Join(from, "charly.yml")); err != nil {
		return fmt.Errorf("no repository document: %w", err)
	}
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != "charly.yml" && filepath.Ext(path) != ".cue" {
			return nil
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
