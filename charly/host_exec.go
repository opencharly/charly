package main

import "strings"

// shouldReexecForHost says whether `charly --host <machine>` runs the command at cmdPath, the path of its words,
// on that machine: every command but `settings`, `version` and `ssh`, which concern this machine.
func shouldReexecForHost(cli *CLI, cmdPath string) bool {
	if cli.Host == "" {
		return false
	}
	head := cmdPath
	if before, _, ok := strings.Cut(cmdPath, " "); ok {
		head = before
	}
	switch head {
	case "settings", "version", "ssh":
		return false
	}
	return true
}
