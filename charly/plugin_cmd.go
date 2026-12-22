package main

import "fmt"

// PluginInternalCmd groups what charly's own scripts ask about the plugins of a project.
type PluginInternalCmd struct {
	List PluginListCmd `cmd:"" help:"list each word of the project and the plugin it resolves to"`
}

// PluginListCmd prints each word of this process's project with the plugin it resolves to.
type PluginListCmd struct{}

func (c *PluginListCmd) Run() error {
	project, err := thisProject()
	if err != nil {
		return err
	}
	for _, p := range project.Scopes[0].Words.schemaPlugins(project.builtins()) {
		for _, key := range p.Keys {
			fmt.Printf("%s\t%s\n", key, p.Label)
		}
	}
	return nil
}
