package main

// host_build_box_ref_resolve.go — the image reference that a box's name stands for.

import (
	"fmt"

	"github.com/opencharly/spec/container"
	"github.com/opencharly/spec/spec"
)

// resolveImageRefForEnsure turns the image identifier a person writes into a full registry reference. A full one stays
// as it is. A short name is a box of cfg, of an import too, under the default registry of the document it stands in.
func resolveImageRefForEnsure(image string, cfg *spec.Config, projectDir string) (string, error) {
	_ = projectDir
	if image == "" {
		return "", fmt.Errorf("empty image")
	}
	if container.LooksLikeFullRef(image) {
		return image, nil
	}
	registry, name, err := resolveBoxImageRegistryName(image, cfg)
	if err != nil {
		return "", err
	}
	return container.ResolveShellImageRef(registry, name, ""), nil
}

// resolveBoxImageRegistryName returns the registry and the repository name of a box's image: the registry of
// the `default:` of its document (D-CANDY-10), and the box's own name without its namespace.
func resolveBoxImageRegistryName(image string, cfg *spec.Config) (registry, name string, err error) {
	if cfg == nil {
		return "", "", fmt.Errorf("short name %q requires a project directory with charly.yml", image)
	}
	_, nsCfg, ok := cfg.ResolveBoxRef(image)
	if !ok {
		return "", "", fmt.Errorf("resolving %q via charly.yml: not found", image)
	}
	if nsCfg.Default != nil {
		registry = string(nsCfg.Default.ImageRegistry)
	}
	return registry, spec.LeafName(image), nil
}
