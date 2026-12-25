package main

// git_client.go — the one git client (spec/refs.GitClient) of this process. Its cache lives in the `cache:` section
// of the machine's own document, whose place CHARLY_DEPLOY_CONFIG can change.

import (
	"sync"

	"github.com/opencharly/spec/refs"
)

var gitClientOnce sync.Once
var gitClientInstance *refs.GitClient

// gitClient returns the git client, made once.
func gitClient() *refs.GitClient {
	gitClientOnce.Do(func() {
		// The singleton honors the PERSISTED bypass (refs.GitClient.SetBypass — the
		// `charly cache bypass` user surface, owned by the plugin-cache command
		// candy): NewGitClient reads the cache: git: bypass flag at construction.
		gitClientInstance = refs.NewGitClient("")
	})
	return gitClientInstance
}
