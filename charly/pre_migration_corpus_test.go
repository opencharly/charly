package main

import "strings"

// preMigrationCandy names one corpus entity that still authors the `volume:` list
// shape, which the current #CandyValue schema rejects, so the value gate excludes
// that ONE entity until it migrates.
//
// Present fact: distro-fedora's `check-enc-volumes` candy still authors the list
// `volume:` shape. Removal trigger: the change that re-pins charly's `box/fedora`
// after opencharly/distro-fedora#163 (category:delivery, type:fix, basis:behavior)
// lands. The exclusion is ONE file-keyed entry and every other candy must validate;
// adding a second entry is a reviewable change, never a wildcard or a silent skip.
type preMigrationCandy struct {
	File string // corpus file path as nodeFormCorpusFiles / the fixture names it
	Kind string // the node's kind discriminator (`candy`)
	Name string // the entity name
}

var preMigrationCandies = []preMigrationCandy{
	{File: "../box/fedora/charly.yml", Kind: "candy", Name: "check-enc-volumes"},
}

// isPreMigrationCandy reports whether (file, kind, name) is exactly one declared
// pre-migration entity.
func isPreMigrationCandy(file, kind, name string) bool {
	for _, e := range preMigrationCandies {
		if e.File == file && e.Kind == kind && e.Name == name {
			return true
		}
	}
	return false
}

// isPreMigrationCandyLoadError reports whether err is the loader's value-gate
// rejection of the ONE named pre-migration candy — and nothing else: the entity name
// AND the `volume:` field must both appear in the message.
func isPreMigrationCandyLoadError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, `node "check-enc-volumes"`) &&
		strings.Contains(msg, "#CandyValue.volume: field not allowed")
}
