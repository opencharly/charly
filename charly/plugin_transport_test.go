package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
)

func TestPluginClientLoggerKeepsNormalShutdownQuietAndRealWarningsVisible(t *testing.T) {
	var output bytes.Buffer
	logger := pluginClientLogger(&output)
	logger.Trace("waiting for stdio data")
	logger.Debug("received EOF, stopping recv loop", "err", errors.New("rpc error: EOF"))
	if output.Len() != 0 {
		t.Fatalf("routine plugin lifecycle diagnostics reached stderr: %q", output.String())
	}
	logger.Warn("plugin failed to stop cleanly", "err", errors.New("forced warning"))
	got := output.String()
	if !strings.Contains(got, "plugin failed to stop cleanly") || !strings.Contains(got, "forced warning") {
		t.Fatalf("real plugin warning was hidden: %q", got)
	}
}

// TestPluginSocketDir_HeldUntilRemoved: the directory every spawned plugin creates its unix
// sockets in is ONE per process, flock-held while plugins may use it (so a concurrent charly's
// stale-temp sweep leaves it alone), and removed with its sockets by reapPlugins. After that a
// later spawn gets a fresh directory instead of a removed path.
func TestPluginSocketDir_HeldUntilRemoved(t *testing.T) {
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
	dir, err := pluginSocketDir()
	if err != nil {
		t.Fatalf("pluginSocketDir: %v", err)
	}
	t.Cleanup(removePluginSocketDir)
	if again, _ := pluginSocketDir(); again != dir {
		t.Fatalf("second call returned %q, want the same directory %q", again, dir)
	}
	if !proc.TempIsHeld(dir) {
		t.Fatalf("socket directory %q must be held while plugins may use it", dir)
	}
	sock := filepath.Join(dir, "plugin123")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	removePluginSocketDir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("socket directory %q must be removed with its sockets, stat err=%v", dir, err)
	}
	next, err := pluginSocketDir()
	if err != nil {
		t.Fatalf("pluginSocketDir after removal: %v", err)
	}
	if next == dir {
		t.Fatalf("a spawn after removal must get a fresh directory, got the removed %q", dir)
	}
	if fi, err := os.Stat(next); err != nil || !fi.IsDir() {
		t.Fatalf("fresh socket directory %q missing: %v", next, err)
	}
}

// TestStartHostSocketInRuntimeRoot proves the per-plugin host service socket lives under the
// runtime root with mode 0600 (D-PROTO-2).
func TestStartHostSocketInRuntimeRoot(t *testing.T) {
	// Keep the fixture root short enough for the platform's Unix socket address.
	root, err := os.MkdirTemp("/tmp", "chrt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("CHARLY_RUNTIME_DIR", root)
	path, stop, err := startHostSocket("probe")
	if err != nil {
		t.Fatalf("startHostSocket: %v", err)
	}
	defer stop()
	if !strings.HasPrefix(path, root+string(filepath.Separator)) {
		t.Fatalf("host socket %q is not under the runtime root %q", path, root)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat host socket: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("host socket mode = %04o, want 0600", got)
	}
}
