package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/spec"
)

// coreOptions are the options of charly itself. They stand before the command, for every command.
type coreOptions struct {
	// Host runs the command on another machine over SSH:
	//
	//   charly --host o.example.org box validate   # runs `charly box validate` on o.example.org
	//   charly --host o box validate               # an alias, from the `hosts` of the settings
	//
	// shouldReexecForHost names the commands that always run on this machine.
	Host             string   `name:"host" env:"CHARLY_HOST" help:"Remote host (alias or user@host[:port]) to run this command on via SSH"`
	HostIdentityFile string   `name:"host-identity-file" env:"CHARLY_HOST_IDENTITY_FILE" help:"SSH identity file for --host" type:"path"`
	HostOption       []string `name:"host-option" env:"CHARLY_HOST_OPTION" help:"OpenSSH option for --host (repeatable, KEY=VALUE)"`

	Dir string `short:"C" name:"dir" placeholder:"DIRECTORY" help:"Run as if started in this directory" type:"path"`

	Refresh bool `name:"refresh" help:"Ask again what each tag of a repository is, except a CalVer tag"`
}

// earlyOptions are the options of charly that reading the project needs: the directory the command line runs
// in, which `-C` names or else is the working directory (D-PROTO-16), and whether tags are asked for again
// (D-STORE-5). The command line cannot be parsed as a whole before that, because the plugins of the project
// bring the commands. The options after the command are the command's own.
func earlyOptions(args []string) (dir string, refresh bool, err error) {
	var line struct {
		coreOptions `embed:""`
		Help        bool     `short:"h"`
		Rest        []string `arg:"" optional:"" passthrough:""`
	}
	parser, err := kong.New(&line, kong.Name("charly"), kong.NoDefaultHelp(), kong.Writers(io.Discard, io.Discard))
	if err != nil {
		return "", false, err
	}
	// The parse with the commands reports what is wrong with an option.
	if _, err := parser.Parse(args); err != nil {
		line.Dir, line.Refresh = "", false
	}
	if line.Dir != "" {
		return line.Dir, line.Refresh, nil
	}
	dir, err = os.Getwd()
	return dir, line.Refresh, err
}

// inNoProject is the error of what needs a project in a directory that has none.
func inNoProject(dir string) error {
	return fmt.Errorf("%s is in no project: no %s with `repo:` stands in it or above it", dir, spec.UnifiedFileName)
}

// projectRoot is the root of the project dir stands in, the nearest directory from it upwards whose
// document has `repo:`, or none outside a project (DESIGN's heading "Parse rules", step 1).
func projectRoot(dir string) (string, error) {
	for {
		file := filepath.Join(dir, spec.UnifiedFileName)
		data, err := os.ReadFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err == nil {
			head, err := readHead(data)
			if head.Repo != "" {
				return dir, nil
			}
			if err != nil {
				return "", fmt.Errorf("%s: %w", file, err)
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", nil
		}
		dir = up
	}
}
