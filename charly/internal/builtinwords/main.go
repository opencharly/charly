// Command builtinwords compares the plugins of a release binary with those D-PLUG-11 of DESIGN names. It prints
// `missing <key>` for a word the binary has to serve and does not, and `not built in: <plugin>` for a plugin it must not
// carry. It prints nothing when the list is right, and the release job publishes only then.
//
// The binary has to serve each kind, verb, capability type and default driver of the tables in DESIGN.cue, each command
// of the table in the chapter "Command line" of DESIGN.md, and each api such a plugin cannot work without.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"go.yaml.in/yaml/v4"
)

func main() {
	design := flag.String("design", "", "directory that holds DESIGN.md and DESIGN.cue")
	builtin := flag.String("builtin", "charly/builtin", "directory with the documents the binary carries of its plugins")
	flag.Parse()
	differences, err := compare(*design, *builtin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "builtinwords: %v\n", err)
		os.Exit(1)
	}
	for _, line := range differences {
		fmt.Println(line)
	}
}

// compare gives a line for each difference between the plugins under builtin and those DESIGN names.
func compare(design, builtin string) ([]string, error) {
	asked, err := schemaWords(filepath.Join(design, "DESIGN.cue"))
	if err != nil {
		return nil, err
	}
	commands, err := commandWords(filepath.Join(design, "DESIGN.md"))
	if err != nil {
		return nil, err
	}
	plugins, err := carriedPlugins(builtin)
	if err != nil {
		return nil, err
	}
	asked = append(asked, commands...)
	var lines []string
	builtIn := map[string]bool{}
	for i := 0; i < len(asked); i++ { // it grows by what each plugin needs that serves a key of it
		served := false
		for _, p := range plugins {
			if !slices.Contains(p.provides, asked[i]) {
				continue
			}
			served = true
			if !builtIn[p.name] {
				builtIn[p.name] = true
				asked = append(asked, p.needs...)
			}
		}
		if !served {
			lines = append(lines, "missing "+asked[i])
		}
	}
	for _, p := range plugins {
		if !builtIn[p.name] {
			lines = append(lines, "not built in: "+p.name)
		}
	}
	slices.Sort(lines)
	return slices.Compact(lines), nil
}

// tablePath is where a table of DESIGN.cue stands: a hidden field of its package.
func tablePath(table string) cue.Path { return cue.MakePath(cue.Hid(table, ":design")) }

// schemaWords are the words of the tables of DESIGN.cue. The roles are capability types too, and core's own.
func schemaWords(file string) ([]string, error) {
	source, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	document := cuecontext.New().CompileBytes(source, cue.Filename(file))
	keys := []string{"kind:candy"}
	roles := map[string]bool{}
	for _, t := range []struct {
		name string
		add  func(field string, value cue.Value) error
	}{
		{"_role", func(role string, _ cue.Value) error { roles[role] = true; return nil }},
		{"_capability", func(word string, _ cue.Value) error {
			if !roles[word] {
				keys = append(keys, "type:"+word)
			}
			return nil
		}},
		{"_subsystemDefault", func(_ string, driver cue.Value) error {
			word, err := driver.String()
			keys = append(keys, "driver:"+word)
			return err
		}},
	} {
		fields, err := document.LookupPath(tablePath(t.name)).Fields()
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, t.name, err)
		}
		found := false
		for fields.Next() {
			found = true
			if err := t.add(fields.Selector().Unquoted(), fields.Value()); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", file, t.name, err)
			}
		}
		if !found {
			return nil, fmt.Errorf("%s: %s is empty", file, t.name)
		}
	}
	for table, role := range map[string]string{"_kindWord": "kind", "_deploymentKindWord": "kind", "_verbWord": "verb"} {
		var words []string
		if err := document.LookupPath(tablePath(table)).Decode(&words); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, table, err)
		}
		if len(words) == 0 {
			return nil, fmt.Errorf("%s: %s is empty", file, table)
		}
		for _, word := range words {
			keys = append(keys, role+":"+word)
		}
	}
	return keys, nil
}

var (
	commandTable = regexp.MustCompile(`(?m)^## [0-9]+\. Command line\n\n((?:\|.*\n)+)`)
	command      = regexp.MustCompile("`([a-z][a-z-]*)")
)

// coreCommands are the commands core answers itself, because no plugin can.
var coreCommands = []string{"help", "version"}

// commandWords are the first words of the commands in the table of the chapter "Command line".
func commandWords(file string) ([]string, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	table := commandTable.FindSubmatch(text)
	if table == nil {
		return nil, fmt.Errorf("%s has no table of commands", file)
	}
	var keys []string
	for _, found := range command.FindAllSubmatch(table[1], -1) {
		if word := string(found[1]); !slices.Contains(coreCommands, word) {
			keys = append(keys, "subcommand:"+strings.ReplaceAll(word, "-", "_"))
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s: its table of commands names none", file)
	}
	return keys, nil
}

// carriedPlugin is a plugin of the binary, with the keys it provides and the apis it cannot work without.
type carriedPlugin struct {
	name            string
	provides, needs []string
}

// carriedPlugins reads the documents under builtin, one directory for each plugin.
func carriedPlugins(builtin string) ([]carriedPlugin, error) {
	files, err := filepath.Glob(filepath.Join(builtin, "*", "charly.yml"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no plugin", builtin)
	}
	var plugins []carriedPlugin
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var nodes map[string]yaml.Node
		if err := yaml.Unmarshal(raw, &nodes); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		p := carriedPlugin{name: filepath.Base(filepath.Dir(file))}
		for _, node := range nodes {
			var candy struct {
				Module  string                          `yaml:"module"`
				Provide map[string]map[string]yaml.Node `yaml:"provide"`
				Need    struct {
					API map[string]yaml.Node `yaml:"api"`
				} `yaml:"need"`
			}
			if node.Kind != yaml.MappingNode || node.Decode(&candy) != nil || candy.Module == "" {
				continue // no plugin candy
			}
			for role, words := range candy.Provide {
				for word := range words {
					p.provides = append(p.provides, role+":"+word)
				}
			}
			for word := range candy.Need.API {
				p.needs = append(p.needs, "api:"+word)
			}
		}
		if len(p.provides) == 0 {
			return nil, fmt.Errorf("%s holds no plugin candy that provides a word", file)
		}
		plugins = append(plugins, p)
	}
	return plugins, nil
}
