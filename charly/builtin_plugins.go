package main

import (
	"path/filepath"
	"slices"

	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/spec"
)

// builtinServing is what a built-in plugin's words resolve to: the copy the binary carries, whose keys
// and module its own document states, or the working tree an override names for its
// repository, which takes every word the copy would serve (D-REF-9).
type builtinServing struct {
	servingPlugin
	Rev      spec.Rev
	Tags     []spec.RepositoryTag
	Override string
}

// serveBuiltins returns what each built-in plugin's words resolve to, and its module, as the document
// of the copy or of the working tree states them.
func serveBuiltins(builtin []builtinPlugin, src repoSource) ([]builtinServing, error) {
	out := make([]builtinServing, 0, len(builtin))
	for _, b := range builtin {
		if src.Override != nil {
			_, overridden, err := src.Override(b.Repo)
			if err != nil {
				return nil, err
			}
			if overridden {
				got, err := src.Read(b.Repo, overrideKey)
				if err != nil {
					return nil, err
				}
				p := servingPlugin{Key: pluginKey(b.Repo, overrideKey), Repo: b.Repo, Dir: filepath.Join(got.Dir, got.Doc.Dir), Tree: got.Tree}
				out = append(out, builtinServing{servingPlugin: p.stating(b.Repo, got.Doc), Override: got.Dir})
				continue
			}
		}
		doc, err := b.document()
		if err != nil {
			return nil, err
		}
		p := servingPlugin{Key: pluginKey(b.Repo, string(b.Rev)), Repo: b.Repo, Tree: b.Tree}
		serving := builtinServing{servingPlugin: p.stating(b.Repo, doc), Rev: b.Rev}
		if b.Tag != "" {
			serving.Tags = []spec.RepositoryTag{b.Tag}
		}
		out = append(out, serving)
	}
	return out, nil
}

// document reads the plugin's repository documents from the files the binary carries.
func (b builtinPlugin) document() (pluginRepoDoc, error) {
	return readRepoDocument(b.Tree, "built-in "+b.Repo)
}

// withBuiltins answers a reference to the rev or the tag of a built-in plugin from the copy the
// binary carries, a resolution already recorded that asks no host (D-CORE-4), and every other
// reference from src.
func withBuiltins(src repoSource, builtin []builtinPlugin) repoSource {
	carried := func(repo, at string) int {
		return slices.IndexFunc(builtin, func(b builtinPlugin) bool {
			return b.Repo == repo && (at == string(b.Rev) || b.Tag != "" && at == string(b.Tag))
		})
	}
	read, prepare := src.Read, src.Prepare
	src.Read = func(repo, at string) (repoRead, error) {
		i := carried(repo, at)
		if i < 0 {
			return read(repo, at)
		}
		doc, err := builtin[i].document()
		return repoRead{Rev: builtin[i].Rev, Doc: doc, Tree: builtin[i].Tree}, err
	}
	if prepare != nil {
		src.Prepare = func(refs []repository.Reference) {
			prepare(slices.DeleteFunc(refs, func(ref repository.Reference) bool { return carried(ref.Repo, ref.At) >= 0 }))
		}
	}
	return src
}
