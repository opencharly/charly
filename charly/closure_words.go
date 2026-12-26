// closure_words.go — which plugin serves a word (D-PLUG-8, D-VAL-16, D-VAL-25).
//
// A document writes plugin words: the kinds, verbs and capability types it names. A project and every
// project it imports resolves the words of its own documents by itself, in one order: its own plugin
// candy, its own `plugin:` entry, the one rev its plugin closure reaches, the built-in plugin. A word
// none of them serves is an error at its file:line, and so is one its closure reaches at two revs
// that the project does not declare.
//
// The resolution is returned as well as judged, one row per written word, so the closure report's
// `used` column reads it instead of walking again.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// servingPlugin is one plugin a word can resolve to: its key, its repository, and what its document
// states. Provide holds the keys it serves, `<class>:<word>`, as that document writes them, and Words the
// same keys in the same order as the documents of a project write them. The key of a plugin of the closure or of a built-in one is `repo@rev`. A
// project's own plugin candy has no repository: its key is the directory of the document that holds
// it and its node name, which Dir and Node give apart. Dir is the directory of the document that states
// the plugin, where its Go module stands; the copy the binary carries has none, for nothing is built of it.
type servingPlugin struct {
	Key      string
	Of       string // the repository its words are named after, which each of its releases shares
	Repo     string
	Dir      string
	Node     string
	Module   spec.Module
	Tree     fs.FS
	Provide  []spec.Key
	Words    []spec.Key
	APIs     []spec.Word                 // it needs or uses
	Rows     []spec.Word                 // of core it needs or uses
	Secrets  map[spec.Name]spec.HostPath // it needs or uses, with the host file its candy names
	Packages candyPackages               // the OS packages it runs on
}

// stating is p with what the document of its repository repo states.
func (p servingPlugin) stating(repo string, doc pluginRepoDoc) servingPlugin {
	p.Of, p.Module, p.Provide, p.Words, p.APIs, p.Rows, p.Secrets = repo, doc.Module, doc.Keys, writtenKeys(repo, doc.Keys), doc.APIs, doc.Rows, doc.Secrets
	p.Packages = doc.Packages
	return p
}

// firstPartyOwner owns charly's own plugins, whose words are written without a namespace.
const firstPartyOwner = "github.com/opencharly"

// mayList refuses a plugin of another owner, of the repository repo, that lists `secret`, `local_document` or `run`: every
// secret and the whole local document are charly's own commands' to write (D-SEC-4, D-DOC-4), and a command that is
// started has the rights of its own plugin (D-PROTO-25).
func (p servingPlugin) mayList(repo string) error {
	for _, row := range p.Rows {
		if path.Dir(repo) != firstPartyOwner && slices.Contains([]spec.Word{secretStore, "local_document", opRun}, row) {
			return fmt.Errorf("%s lists the row %s under `host`, which only charly's own plugins may", p.Key, row)
		}
	}
	return nil
}

// writtenKeys are the keys a plugin serves as documents write them. A first-party repository is named for its
// one word (D-PLUG-1), and only that word is written bare. Every other word is written under the plugin's
// namespace, so it never shadows a first-party one (D-PLUG-7). A command is typed the same way. An api has a
// name of its own: it is under the namespace when a word of its plugin is, or when the plugin is of another owner.
func writtenKeys(repo string, keys []spec.Key) []spec.Key {
	firstParty := path.Dir(repo) == firstPartyOwner
	bare := func(key spec.Key) bool {
		role, word, _ := strings.Cut(string(key), ":")
		return role == "api" || firstParty && strings.ReplaceAll(word, "_", "-") == string(pluginWord(repo))
	}
	apart := !firstParty || slices.ContainsFunc(keys, func(k spec.Key) bool { return !bare(k) })
	written := slices.Clone(keys)
	for i, key := range keys {
		role, word, _ := strings.Cut(string(key), ":")
		if !bare(key) || role == "api" && apart {
			written[i] = spec.Key(role + ":" + string(pluginWord(repo)) + "." + word)
		}
	}
	return written
}

// ownPlugin is the plugin candy named node of the document in dir.
func ownPlugin(dir, node string, tree fs.FS) servingPlugin {
	return servingPlugin{Key: dir + "#" + node, Dir: dir, Node: node, Tree: tree}
}

func (p servingPlugin) serves(word spec.Key) bool { return slices.Contains(p.Words, word) }

// documentWords is one document's written words, as the parse classified them.
type documentWords struct {
	Document string
	Words    []spec.WordUse
}

// wordScope is one project of the load, the root or an import, with what its words resolve to.
type wordScope struct {
	Docs     []documentWords
	Own      []servingPlugin // the project's own plugin candies
	Declared []servingPlugin // the plugins the project's own `plugin:` declares
	Reached  []servingPlugin // every plugin of its plugin closure, the declared ones included
}

// wordRow is one written word resolved: the document and line it is written on, and the plugin that
// serves it.
type wordRow struct {
	Document string
	Line     int
	Word     spec.Key
	Plugin   servingPlugin
}

// resolveWords resolves every word the scope's documents write.
func resolveWords(s wordScope, builtin []servingPlugin) ([]wordRow, error) {
	var rows []wordRow
	for _, doc := range s.Docs {
		for _, w := range doc.Words {
			plugin, err := resolveUse(s, builtin, doc.Document, w)
			if err != nil {
				return rows, err
			}
			rows = append(rows, wordRow{Document: doc.Document, Line: int(w.Line), Word: wordKey(w), Plugin: plugin})
		}
	}
	return rows, nil
}

// resolveUse is the plugin that serves a word where a document writes it (D-VAL-16).
func resolveUse(s wordScope, builtin []servingPlugin, file string, w spec.WordUse) (servingPlugin, error) {
	plugin, err := resolveWord(s, builtin, wordKey(w))
	if err != nil {
		err = fmt.Errorf("%s:%d: %s word %q %w", file, w.Line, w.Class, w.Word, err)
	}
	return plugin, err
}

func wordKey(w spec.WordUse) spec.Key { return spec.Key(w.Class + ":" + string(w.Word)) }

var errUnserved = errors.New("is served by no plugin of this project's plugin closure, no built-in plugin and no plugin candy of its own: declare the plugin that owns it, or remove the word")

// resolveWord returns the plugin that serves word in the scope, by the order of D-PLUG-8.
// The word's repository is the one of any plugin known to serve it. The rev the order selects for
// that repository serves the word or the word is an error: no other rev is put in its place.
func resolveWord(s wordScope, builtin []servingPlugin, word spec.Key) (servingPlugin, error) {
	var own []servingPlugin
	for _, p := range s.Own {
		if p.serves(word) {
			own = append(own, p)
		}
	}
	owners := map[string]bool{}
	for _, p := range slices.Concat(own, s.Reached, builtin) {
		if p.serves(word) {
			owners[p.Repo] = true
		}
	}
	for _, step := range [][]servingPlugin{own, s.Declared, s.Reached, builtin} {
		found := map[string]servingPlugin{}
		for _, p := range step {
			if owners[p.Repo] {
				found[p.Key] = p
			}
		}
		if len(found) == 0 {
			continue
		}
		keys := make([]string, 0, len(found))
		for k := range found {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) > 1 {
			return servingPlugin{}, fmt.Errorf("resolves to %s, and the project does not choose one: declare the one it uses", strings.Join(keys, " and "))
		}
		if !found[keys[0]].serves(word) {
			return servingPlugin{}, fmt.Errorf("is not served by %s, the version this project resolves that plugin to", keys[0])
		}
		return found[keys[0]], nil
	}
	role, bare, _ := strings.Cut(string(word), ":")
	for _, p := range slices.Concat(s.Own, s.Reached, builtin) {
		for _, key := range p.Words {
			if served, ok := strings.CutPrefix(string(key), role+":"); ok && strings.HasSuffix(served, "."+bare) {
				return servingPlugin{}, fmt.Errorf("is no first-party word: %s serves %q", p.Key, served)
			}
		}
	}
	return servingPlugin{}, errUnserved
}
