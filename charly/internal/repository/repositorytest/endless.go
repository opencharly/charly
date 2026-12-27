// Package repositorytest has a host for the tests of what asks a repository.
package repositorytest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// patience is how long a host goes on with an answer before the test fails. No test waits for it: it only ends one that
// would never end.
const patience = 2 * time.Minute

// EndlessHost stands for every host git asks over https, until the test is over. Its answers never end and never pause,
// so git does not give up on one: only what stops git ends it, however slow the machine is. asked is called with the
// first question. The test fails if git still reads an answer when patience is over, also a git the test left behind.
func EndlessHost(t *testing.T, asked func()) {
	t.Helper()
	var first sync.Once
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first.Do(asked)
		over, next := time.After(patience), time.NewTicker(100*time.Millisecond)
		defer next.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-over:
				t.Errorf("nothing ended the git that asks for %s", r.URL)
				return
			case <-next.C:
				_, _ = w.Write(make([]byte, 1000))
				_ = http.NewResponseController(w).Flush()
			}
		}
	}))
	t.Cleanup(host.Close) // it waits until each question is over
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[url \""+host.URL+"/\"]\n\tinsteadOf = https://\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}
