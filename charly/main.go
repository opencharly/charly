package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/opencharly/spec/exitcode"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/proc"
	"golang.org/x/term"
)

// CLI defines the command-line interface structure
type CLI struct {
	// Plugins are the commands of the plugins of the project.
	kong.Plugins

	coreOptions `embed:""`

	Plugin      PluginInternalCmd      `cmd:"" name:"__plugin" hidden:"" help:"internal: plugin server/relay plumbing"`
	AgentTarget AgentTargetInternalCmd `cmd:"" name:"__agent-target" hidden:"" help:"internal: serve generic provider gRPC over stdio"`
	CliModel    CliModelCmd            `cmd:"" name:"__cli-model" hidden:"" help:"internal: emit the CLI command tree as JSON (spec.CLIModel) for the out-of-process MCP bridge"`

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

// reapPlugins stops every plugin process this process started. It may run more than once.
func reapPlugins() {
	plugins.Close()
}

// seedDevRepoOverrides installs the out-of-process -dev-plugin overrides this build was generated
// with (devRepoOverrideEntries, written by charly/internal/pluginsgen) into CHARLY_REPO_OVERRIDE.
// A no-op on any build without one, and on any run where the user already set the variable —
// the override names LOCAL checkouts of unmerged work, so a build artefact must never silently
// displace a value a person set deliberately.
func seedDevRepoOverrides() {
	if len(devRepoOverrideEntries) == 0 || os.Getenv(proc.RepoOverrideEnv) != "" {
		return
	}
	if err := os.Setenv(proc.RepoOverrideEnv, strings.Join(devRepoOverrideEntries, ",")); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: seeding %s: %v\n", proc.RepoOverrideEnv, err)
	}
}

func main() {
	// Signal hygiene, armed FIRST because plugins connect long before dispatch (the
	// preflight phase runs one): on SIGTERM/SIGINT/SIGHUP the registered temp paths are
	// removed and every connected out-of-process plugin server is reaped, with its socket
	// directory.
	proc.RegisterShutdownHook(reapPlugins)
	proc.InstallSignalHandler()

	// This process IS the charly CLI of the build it was stamped with. The check-instance path
	// (D-CHK-4) reads the running charly's release through kit.CharlyVersionOf, which answers for
	// THIS executable from this registration and refuses a process that registered none — a
	// `go test` binary must never re-execute itself. Registered before any plugin connects or
	// command dispatches; it lasts the process (the returned restore is for a test's own use).
	proc.RegisterCharlyCLI(BuildCalVer)

	// Everything below runs as if charly had been started in the directory `-C` names. Where it does not
	// exist, `--host` can still send the command to the machine that has it.
	dir, unreachable := commandDirectory(os.Args[1:])
	if unreachable == nil {
		unreachable = os.Chdir(dir)
	}

	// Load project .env into process environment before any config resolution.
	// Real env vars take precedence over .env values.
	if dir, err := os.Getwd(); err == nil {
		if err := hostenv.LoadProcessDotenv(dir); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: loading .env: %v\n", err)
		}
	}

	// A dev build names the working trees of the plugins that run beside it. The .env file and the environment win.
	seedDevRepoOverrides()

	var cli CLI
	// The plugins of the project bring its commands, so it is read before the command line is parsed. When it
	// cannot be read, the built-in plugins still bring theirs: `charly migrate` runs in just such a project.
	registered, unread := thisProject()
	if unread != nil {
		fmt.Fprintf(os.Stderr, "charly: only the built-in commands are here, because the project cannot be read: %v\n", unread)
		if registered, unread = registerProjects(&project{}, nil, builtinPlugins, repoSource{}); unread != nil {
			fmt.Fprintf(os.Stderr, "charly: %v\n", unread)
			os.Exit(1)
		}
	}
	var commands map[string]pluginCommand
	cli.Plugins, commands = pluginCommands(registered)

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

	if unreachable != nil {
		fmt.Fprintf(os.Stderr, "charly: %v\n", unreachable)
		os.Exit(1)
	}

	// Remove the temporary files that a killed charly left behind (spec proc SweepStaleTemps).
	//
	// Every plugin process is stopped however this one ends: by the hook armed at the top of main for a signal,
	// by the defer for a return or a panic, and by the call before each os.Exit, which skips the defer. If this
	// process is killed, its sockets close, and a plugin ends with them.
	proc.SweepStaleTemps()
	defer reapPlugins()

	var err error
	if command, ok := typedCommand(ctx.Command(), commands); ok {
		err = dispatchCommand(command)
	} else {
		err = ctx.Run()
	}
	// Reap connected plugin servers NOW: every post-dispatch exit below uses
	// os.Exit (CheckFailExitCode / FatalIfErrorf), which skips the deferred
	// reapPlugins above. All plugin connections happen during dispatch, so this
	// single point covers the error AND check-fail exits. Idempotent with the
	// defer (Registry.Close nils its closers under the lock).
	reapPlugins()
	// `charly check` distinguishes "the thing under test is broken" from "the
	// command/usage/infra errored" via a distinct exit code: 0 = pass,
	// 1 = command error (Kong's FatalIfErrorf default), 2 = check checks
	// failed, 3 = skipped for an absent host prereq. A command says
	// its exit code by an *exitcode.ExitCodeError.
	if err != nil {
		if ece, ok := errors.AsType[*exitcode.ExitCodeError](err); ok && ece.Code != 0 {
			fmt.Fprintln(os.Stderr, FormatCLIError(err))
			os.Exit(ece.Code) //nolint:gocritic // reapPlugins() called explicitly above before this os.Exit; the deferred reap is a redundant safety net
		}
	}
	ctx.FatalIfErrorf(FormatCLIError(err))
}
