package main

import (
	"sync"

	"github.com/opencharly/spec/spec"
)

// connectedPlugins records which program serves each plugin of this process.
type connectedPlugins struct {
	mu      sync.RWMutex
	entries []spec.DeployConnectedPlugin
}

// connectedPluginSet is the one record of this process.
var connectedPluginSet = &connectedPlugins{}

// recordOne adds one served plugin, idempotently on (key, leaf, view_path). A same-key entry
// with a DIFFERENT served binary is kept as its own entry rather than overwritten: it is a
// second build the process connected, and choosing between them is not this registry's call.
func (c *connectedPlugins) recordOne(e spec.DeployConnectedPlugin) {
	if e.Key == "" || e.Leaf == "" || e.ViewPath == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, have := range c.entries {
		if have.Key == e.Key && have.Leaf == e.Leaf && have.ViewPath == e.ViewPath {
			return
		}
	}
	c.entries = append(c.entries, e)
}

// snapshot returns a COPY, in load order, so a caller can never mutate the registry through the
// slice it was handed.
func (c *connectedPlugins) snapshot() []spec.DeployConnectedPlugin {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.entries) == 0 {
		return nil
	}
	out := make([]spec.DeployConnectedPlugin, len(c.entries))
	copy(out, c.entries)
	return out
}

// forget clears the registry. TEST-ONLY: a Go test that connects a plugin fixture owns the
// process, and leaving one test's entries visible to the next would make an assertion about the
// connected set depend on test order.
func (c *connectedPlugins) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
}

// recordConnectedPluginFromLoad records one plugin. Its name is the one bakedPluginFileName gives its program.
func recordConnectedPluginFromLoad(key, viewPath, srcDir string, providers []string) {
	connectedPluginSet.recordOne(spec.DeployConnectedPlugin{
		Key:       key,
		Leaf:      bakedPluginFileName(key),
		ViewPath:  viewPath,
		SrcDir:    srcDir,
		Providers: providers,
	})
}
