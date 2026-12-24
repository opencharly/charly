package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// bakedPluginDir is where the charly package installs plugins. CHARLY_PLUGIN_DIR names a directory that is
// searched before it, and CHARLY_PLUGIN_ONLY=1 leaves this one out.
const bakedPluginDir = "/usr/lib/charly/plugins"

// packagedInstallExe is the executable path `packagedInstall` inspects. A var (not a direct
// os.Executable call) so tests can simulate a packaged vs dev/worktree install without
// relocating the test binary.
var packagedInstallExe = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}()

// packagedInstallDirs are the FHS bin dirs that own bakedPluginDir. The packaged install (the
// charly candy's distro package) places the binary at /usr/bin/charly and bakes plugins to
// /usr/lib/charly/plugins; a binary anywhere else is a dev/worktree build, and the FHS plugin
// dir belongs to a DIFFERENT charly install whose plugins were built against a different API
// version (issue #328).
var packagedInstallDirs = []string{"/usr/bin", "/usr/local/bin"}

// packagedInstall reports whether the running charly binary is itself installed in the FHS
// location that owns bakedPluginDir. Only a packaged install (or a deployed container, where
// the charly candy installs the binary to /usr/bin/charly) may load the FHS plugin dir; a
// dev/worktree binary must not silently reach into the installed package's plugins.
func packagedInstall() bool {
	dir := filepath.Dir(packagedInstallExe)
	for _, d := range packagedInstallDirs {
		if dir == d {
			return true
		}
	}
	return false
}

// devPluginDirWarned gates the one-time warning in warnSkippedFHSPlugins so a dev binary does
// not spam the warning on every invocation.
var devPluginDirWarned sync.Once

// warnSkippedFHSPlugins emits a one-time loud warning when the running binary is a dev/worktree
// build (not installed at the FHS location) but the installed package's plugin dir exists with
// baked plugins. The dev binary deliberately does NOT load them — they were built against a
// different charly version (issue #328) — and the warning makes that skip visible instead of
// silent.
func warnSkippedFHSPlugins() {
	devPluginDirWarned.Do(func() {
		entries, err := os.ReadDir(bakedPluginDir)
		if err != nil {
			return // no installed package plugins — nothing to warn about
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".providers") {
				fmt.Fprintf(os.Stderr, "WARNING: charly is a dev/worktree build (not installed at %s); NOT loading the installed package's plugins from %s (they may be built against a different charly version). Set CHARLY_PLUGIN_DIR to load plugins from a custom location.\n", strings.Join(packagedInstallDirs, " or "), bakedPluginDir)
				return
			}
		}
	})
}

// bakedPluginDirs returns the plugin directories to search: $CHARLY_PLUGIN_DIR first, then the package's own.
// $CHARLY_PLUGIN_ONLY=1 leaves the package's out, and so does a charly that is not the installed one, because
// those plugins belong to another build.
func bakedPluginDirs() []string {
	dirs := []string{}
	if d := os.Getenv("CHARLY_PLUGIN_DIR"); d != "" {
		dirs = append(dirs, d)
	}
	if os.Getenv("CHARLY_PLUGIN_ONLY") == "1" {
		return dirs
	}
	if !packagedInstall() {
		warnSkippedFHSPlugins()
		return dirs
	}
	return append(dirs, bakedPluginDir)
}

// bakedPluginBinaries maps a word with its class, such as `subcommand:mcp`, to the program that lies in a plugin
// directory. A word may exist in two classes.
var bakedPluginBinaries = map[string]string{}

// discoverBakedPluginWords reads the `.providers` file beside each program of the plugin directories. It
// registers the commands and records the program of every word. It starts nothing.
func discoverBakedPluginWords() {
	for _, dir := range bakedPluginDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".providers") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			binPath := filepath.Join(dir, strings.TrimSuffix(e.Name(), ".providers"))
			for _, line := range strings.Split(string(data), "\n") {
				class, word, parent, ok := splitCapability(strings.TrimSpace(line))
				if !ok {
					continue
				}
				if class == ClassCommand {
					registerDeclaredExternalCommand(word, parent)
				}
				// FIRST dir wins (CHARLY_PLUGIN_DIR ahead of the FHS path): a word that
				// $CHARLY_PLUGIN_DIR lacks still comes from the FHS path.
				if _, seen := bakedPluginBinaries[providerKey(class, word, parent)]; !seen {
					bakedPluginBinaries[providerKey(class, word, parent)] = binPath
				}
			}
		}
	}
}
