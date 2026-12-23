package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/alecthomas/kong"
	"github.com/opencharly/spec/exitcode"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/proc"
	"golang.org/x/term"
)

// CLI defines the command-line interface structure
type CLI struct {
	// Plugins are the commands of the plugins beside the binary.
	kong.Plugins

	// Host enables "run this command on a remote machine" semantics.
	// When set, charly re-execs itself over SSH on the target host:
	//
	//   charly --host o.example.org status        # runs `charly status` on o.example.org
	//   charly --host o vm list                   # alias lookup via `charly settings set hosts.o …`
	//
	// Commands marked LocalOnly (settings, version, ssh tunnel) are
	// not re-execed — they always run on the local machine. See
	// charly/host_exec.go for the exec dispatch.
	Host             string   `name:"host" env:"CHARLY_HOST" help:"Remote host (alias or user@host[:port]) to run this command on via SSH"`
	HostIdentityFile string   `name:"host-identity-file" env:"CHARLY_HOST_IDENTITY_FILE" help:"SSH identity file for --host" type:"path"`
	HostOption       []string `name:"host-option" env:"CHARLY_HOST_OPTION" help:"OpenSSH option for --host (repeatable, KEY=VALUE)"`

	// Dir is the project directory that every build-mode command resolves
	// charly.yml / candy/ relative to. Default is the process
	// cwd. Useful for MCP servers and remote agents that run outside a
	// project checkout — set CHARLY_PROJECT_DIR or pass -C / --dir to point at
	// a mounted project root. Build-mode commands call os.Getwd()
	// unconditionally; when this flag is set, main() chdirs before Kong's
	// ctx.Run() so every existing call site picks up the change.
	Dir string `short:"C" name:"dir" env:"CHARLY_PROJECT_DIR" help:"Project directory containing charly.yml (default: cwd)" type:"path"`

	// Repo points charly at a remote git repo as the project source instead
	// of cwd / --dir. Spec is OWNER/REPO[@REF] (auto-prefixed with
	// github.com/) or HOST/OWNER/REPO[@REF]. The literal "default" expands
	// to opencharly/charly. main() resolves this to a local cache path
	// (the cache root's repos/...) and falls through into the existing --dir
	// chdir block, so every os.Getwd() site Just Works. Mutually exclusive
	// with --dir.
	Repo string `name:"repo" env:"CHARLY_PROJECT_REPO" placeholder:"OWNER/REPO[@REF]" help:"Read charly.yml from a remote git repo (e.g. opencharly/charly). Use 'default' for opencharly/charly."`

	CliModel CliModelCmd `cmd:"" name:"__cli-model" hidden:"" help:"internal: emit the CLI command tree as JSON (spec.CLIModel) for the out-of-process MCP bridge"`

	// version is core's own: it names the binary itself, so it answers whatever the project is.
	Version VersionCmd `cmd:"" help:"Print computed CalVer tag"`
}

// VersionCmd prints the computed CalVer tag
type VersionCmd struct{}

func (c *VersionCmd) Run() error {
	// The BINARY's identity (stamped at build time), NOT the wall clock.
	v := CharlyVersion()
	fmt.Println(v)
	if v == "unknown" {
		// A script can tell an unstamped binary by the exit code; the version is printed all the same.
		return fmt.Errorf("unstamped binary (version %q) — build with `scripts/bootstrap-charly.sh`", v)
	}
	return nil
}

func main() {
	// On SIGTERM, SIGINT and SIGHUP the registered temporary files are removed.
	proc.InstallSignalHandler()

	// Load project .env into process environment before any config resolution.
	// Real env vars take precedence over .env values.
	if dir, err := os.Getwd(); err == nil {
		if err := hostenv.LoadProcessDotenv(dir); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: loading .env: %v\n", err)
		}
	}

	// The commands of the plugins beside the binary enter the grammar before it is parsed. Such a command
	// runs as the program of its plugin.
	discoverBakedPluginWords()
	var cli CLI
	var commands map[string]externalCommandDispatch
	cli.Plugins, commands = collectExternalCommandPlugins()

	ctx := kong.Parse(&cli,
		kong.Name("charly"),
		kong.Description("OpenCharly — The hive coding tool for you and your agents."),
		kong.UsageOnError(),
	)

	// After the parse, so that help and a bad flag are answered here, and before the command touches this host.
	if shouldReexecForHost(&cli, ctx.Command()) {
		controllerBin, err := activeCharlyBinary()
		if err != nil {
			fmt.Fprintf(os.Stderr, "charly: --host %q: resolve active controller: %v\n", cli.Host, err)
			os.Exit(2)
		}
		wantTTY := term.IsTerminal(int(os.Stdin.Fd()))
		os.Exit(hostenv.ReexecOverSSH(cli.Host, cli.HostIdentityFile, cli.HostOption, controllerBin, CharlyVersion(), wantTTY))
	}

	// --repo names the directory of a remote project, so it and --dir exclude each other.
	if cli.Repo != "" {
		if cli.Dir != "" {
			fmt.Fprintln(os.Stderr, "charly: --repo and --dir are mutually exclusive")
			os.Exit(1)
		}
		path, err := ResolveProjectRepo(cli.Repo)
		if err != nil {
			fmt.Fprintf(os.Stderr, "charly: cannot resolve --repo %q: %v\n", cli.Repo, err)
			os.Exit(1)
		}
		cli.Dir = path
	}
	if cli.Dir != "" {
		if err := os.Chdir(cli.Dir); err != nil {
			fmt.Fprintf(os.Stderr, "charly: cannot chdir to --dir %q: %v\n", cli.Dir, err)
			os.Exit(1)
		}
	}

	// Remove the temporary files that a killed charly left behind (spec proc SweepStaleTemps).
	proc.SweepStaleTemps()

	var err error
	if d, sub, ok := resolveCommandDispatch(ctx.Command(), commands); ok {
		err = dispatchCommand(d, sub)
	} else {
		err = ctx.Run()
	}
	// A command says its exit code by an *exitcode.ExitCodeError.
	if err != nil {
		if ece, ok := errors.AsType[*exitcode.ExitCodeError](err); ok && ece.Code != 0 {
			fmt.Fprintln(os.Stderr, FormatCLIError(err))
			os.Exit(ece.Code)
		}
	}
	ctx.FatalIfErrorf(FormatCLIError(err))
}
