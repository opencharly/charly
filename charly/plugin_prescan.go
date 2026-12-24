package main

// plugin_prescan.go — the commands that plugins declare, known without starting a plugin.

import "sync"

// The commands of the plugin directories. discoverBakedPluginWords fills the map, and declaredDeployMu guards it.
var (
	declaredDeployMu sync.RWMutex
	// declaredExternalCommand holds the commands: the key of each (providerKey), with its parent or "". A command
	// under another one and a command of the same name at the top are two entries.
	declaredExternalCommand = map[string]string{}
)

// registerDeclaredExternalCommand records one declared external command word with its
// PARENT ("" for a top-level command; e.g. "box" for `charly box generate`), keyed by the
// capability identity so a nested command and its top-level same-word twin coexist.
func registerDeclaredExternalCommand(word, parent string) {
	if word == "" {
		return
	}
	declaredDeployMu.Lock()
	declaredExternalCommand[providerKey(ClassCommand, word, parent)] = parent
	declaredDeployMu.Unlock()
}

// declaredExternalCommandIdentities returns a copy of declaredExternalCommand, from which
// collectExternalCommandPlugins builds the grammar.
func declaredExternalCommandIdentities() map[string]string {
	declaredDeployMu.RLock()
	defer declaredDeployMu.RUnlock()
	out := make(map[string]string, len(declaredExternalCommand))
	for k, parent := range declaredExternalCommand {
		out[k] = parent
	}
	return out
}
