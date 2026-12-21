// closure_words.go — one walk over the words a project's documents write (D-VAL-16, D-VAL-25).
//
// A document writes plugin words: the kinds, verbs and capability types it names. Every one of them
// is served by a plugin of the project's plugin closure (D-PLUG-4), or by a plugin candy of the same
// document; a word no plugin serves is an error at its file:line (D-PLUG-4), and a word whose
// repository the closure reaches at two releases, with none of them declared by the project, has no
// one release to resolve to (D-VAL-25).
//
// The walk RETURNS its resolution as well as judging it: one row per written word, with the release
// its repository resolved to and the plugin that serves it. A second reader takes the rows rather
// than walking again (C4) — the `used` column of a plugin report, and the unused-declaration error
// of D-PLUG-6, which reads whether a declaration served any word.
package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// walkPlugin is one plugin of a project's plugin closure: the release it resolved to, whether
// the project's own document declares it (rather than reaching it through another plugin's
// document), and the words it serves as "<class>:<word>".
type walkPlugin struct {
	Repo     string
	Release  string
	Declared bool
	Words    []string
}

// documentWords is one document's written words, as the parse classified them.
type documentWords struct {
	Document string
	Words    []spec.WordUse
}

// wordRow is one written word resolved: the document and line it is written on, the plugin of the
// closure that serves it, and the release that plugin's repository resolved to.
type wordRow struct {
	Document string
	Line     int
	Class    string
	Word     string
	Repo     string
	Release  string
	ServedBy bool
}

// walkWords resolves every word the documents write against the closure. A word no plugin serves
// fails at its document and line (D-VAL-16), and the rows read so far come back with that error. A
// word whose repository the closure reaches at two releases, with none of them declared by the
// project, fails naming the word, the plugins and both releases (D-VAL-25).
func walkWords(docs []documentWords, closure []walkPlugin) ([]wordRow, error) {
	served := map[string][]walkPlugin{}
	for _, p := range closure {
		for _, w := range p.Words {
			served[w] = append(served[w], p)
		}
	}

	var rows []wordRow
	for _, doc := range docs {
		for _, w := range doc.Words {
			key := w.Class + ":" + string(w.Word)
			plugin, ok := pickServing(served[key])
			row := wordRow{Document: doc.Document, Line: int(w.Line), Class: w.Class, Word: string(w.Word)}
			if ok {
				row.Repo, row.Release, row.ServedBy = plugin.Repo, plugin.Release, true
			}
			rows = append(rows, row)
			if !ok {
				return rows, fmt.Errorf("%s:%d: %s word %q is served by no plugin of this project's plugin closure: declare the plugin that owns it, or remove the word", doc.Document, w.Line, w.Class, w.Word)
			}
			// D-VAL-25, for THIS word: the repository it resolved to must be reached at one release,
			// or the project must declare which one. A repository the closure carries twice but no
			// word resolves to says nothing about the words written.
			if err := oneRelease(row, served[key]); err != nil {
				return rows, err
			}
		}
	}
	return rows, nil
}

// oneRelease enforces D-VAL-25 for one written word: the plugins that serve it are the project's own
// declaration, or they are one release. Two releases with none declared fail naming the word, the
// plugins and both releases, which is what the requirement asks the error to carry.
func oneRelease(row wordRow, serving []walkPlugin) error {
	declared := false
	releases := map[string]bool{}
	for _, p := range serving {
		releases[p.Release] = true
		if p.Declared {
			declared = true
		}
	}
	if declared || len(releases) < 2 {
		return nil
	}
	tags := make([]string, 0, len(releases))
	for tag := range releases {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	names := make([]string, 0, len(serving))
	for _, p := range serving {
		names = append(names, p.Repo+"@"+p.Release)
	}
	sort.Strings(names)
	return fmt.Errorf("%s:%d: %s word %q resolves to two releases, %s, served by %s, and the project declares neither: declare the one it uses", row.Document, row.Line, row.Class, row.Word, strings.Join(tags, " and "), strings.Join(names, ", "))
}

// pickServing returns the plugin that serves a word. A word served by one plugin is that plugin; one
// served by several is the project's own declaration, when it declares one of them, so two plugins
// never both claim the word by accident.
func pickServing(plugins []walkPlugin) (walkPlugin, bool) {
	if len(plugins) == 0 {
		return walkPlugin{}, false
	}
	for _, p := range plugins {
		if p.Declared {
			return p, true
		}
	}
	return plugins[0], true
}

// usedPlugins judges the words the project's documents write against its plugin closure through the
// one walk (D-VAL-16, D-VAL-25) and returns the closure with each plugin's Used set. A plugin's
// Provide keys are the words it serves; it is the project's own declaration when one of its Via
// paths has one name; a plugin answered by a working tree (D-REF-9) resolves to its override path.
// The walk's error, a word no plugin serves or one resolved at two releases, comes back as it is.
func usedPlugins(docs map[string][]spec.WordUse, closure []spec.ClosurePlugin) ([]spec.ClosurePlugin, error) {
	resolved := func(p spec.ClosurePlugin) string {
		if p.Override != "" {
			return string(p.Override)
		}
		return string(p.Release)
	}
	plugins := make([]walkPlugin, len(closure))
	for i, p := range closure {
		words := make([]string, len(p.Provide))
		for j, k := range p.Provide {
			words[j] = string(k)
		}
		declared := false
		for _, via := range p.Via {
			if len(via) == 1 {
				declared = true
			}
		}
		plugins[i] = walkPlugin{Repo: string(p.Repo), Release: resolved(p), Declared: declared, Words: words}
	}
	names := make([]string, 0, len(docs))
	for n := range docs {
		names = append(names, n)
	}
	sort.Strings(names)
	written := make([]documentWords, len(names))
	for i, n := range names {
		written[i] = documentWords{Document: n, Words: docs[n]}
	}
	rows, err := walkWords(written, plugins)
	if err != nil {
		return nil, err
	}
	served := map[string]bool{}
	for _, r := range rows {
		if r.ServedBy {
			served[r.Repo+"@"+r.Release] = true
		}
	}
	out := make([]spec.ClosurePlugin, len(closure))
	for i, p := range closure {
		p.Used = served[string(p.Repo)+"@"+resolved(p)]
		out[i] = p
	}
	return out, nil
}
