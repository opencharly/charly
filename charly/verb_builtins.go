package main

// verb_builtins.go — `plugin`, the one check verb of this module.

// pluginVerb is the `plugin:` discriminator of a check step.
type pluginVerb struct{ builtinVerbBase }

func (pluginVerb) Reserved() string { return "plugin" }
