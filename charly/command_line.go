package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/alecthomas/kong"

	"github.com/opencharly/spec/spec"
)

// coreOptions are the options of charly itself. They stand before the command, for every command; `--format` may stand
// after it too.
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

	Format string `name:"format" enum:"text,json" default:"text" help:"The form of what the command prints: text or json"`

	Refresh bool `name:"refresh" help:"Ask again what each tag of a repository is, except a CalVer tag, and fetch again what is damaged in the cache"`
}

// outputFormats are the forms `--format` takes (D-CLI-4).
var outputFormats = []string{"text", "json"}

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
// document has `repo:`, or none outside a project (DESIGN's heading "Parse rules", step 1). A document on the way that
// cannot be read may be a root too, unless it is one of the documents of the project above it (D-LOAD-7).
func projectRoot(dir string) (string, error) {
	var passed []string
	var unread []error
	pass := func(file string, err error) {
		passed, unread = append(passed, file), append(unread, err)
	}
	for {
		file := filepath.Join(dir, spec.UnifiedFileName)
		data, err := os.ReadFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			pass(file, err)
		}
		if err == nil {
			head, err := readHead(data)
			if head.Root {
				if err := notItsDocuments(dir, passed, unread); err != nil {
					return "", err
				}
				return dir, nil
			}
			if err != nil {
				pass(file, fmt.Errorf("%s: %w", file, err))
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.Join(unread...)
		}
		dir = up
	}
}

// notItsDocuments is what is wrong with the files, by unread, that are no document of the project in root.
func notItsDocuments(root string, files []string, unread []error) error {
	if len(files) == 0 {
		return nil
	}
	var p project
	_ = p.readFiles(os.DirFS(root)) // the load reports what is wrong with the project
	var errs []error
	for i, file := range files {
		if !slices.ContainsFunc(p.Files, func(f projectFile) bool { return filepath.Join(root, f.Name) == file }) {
			errs = append(errs, unread[i])
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.Join(append(errs, p.Hidden...)...) // what hides a document may hide this one
}
