package main

import (
	"context"
	"encoding/json"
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
	// Plugins are the commands of the plugins of the project, and of the built-in plugins.
	kong.Plugins

	coreOptions `embed:""`

	// version is core's own: it names the binary itself, so it answers whatever the project is.
	Version VersionCmd `cmd:"" help:"Print the version of this binary"`
}

// VersionCmd prints the version of this binary.
type VersionCmd struct{}

func (c *VersionCmd) Run(cli *CLI) error {
	// The BINARY's identity (stamped at build time), NOT the wall clock.
	v := CharlyVersion()
	if cli.Format == "json" {
		if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"version": v}); err != nil {
			return err
		}
	} else {
		fmt.Println(v)
	}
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

// endAtSignals has SIGTERM, SIGINT and SIGHUP give the terminal back and stop every plugin process. The terminal comes
// first, because a plugin may take its time to stop.
func endAtSignals() {
	proc.RegisterShutdownHook(typedKeys.end)
	proc.RegisterShutdownHook(reapPlugins)
	proc.InstallSignalHandler()
}

func main() { os.Exit(run()) }

// run is the program, and gives its exit code. Every plugin process is stopped however it ends: by the hook for
// a signal, by the defer for a return or a panic, and by exit where the command line itself ends the program,
// which skips the defer. When the process is killed its sockets close, and a plugin ends with them.
func run() int {
	exit := func(code int) {
		reapPlugins()
		os.Exit(code)
	}
	defer reapPlugins()

	// First of all, because plugins start before the command does: SIGTERM, SIGINT and SIGHUP stop every plugin
	// process and remove the temporary files this process registered.
	endAtSignals()

	// Everything below runs as if charly had been started in the directory `-C` names. Where it does not
	// exist, `--host` can still send the command to the machine that has it.
	dir, refresh, unreachable := earlyOptions(os.Args[1:])
	refreshTags = refresh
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

	var cli CLI
	// The plugins of the project bring its commands, so it is read before the command line is parsed. When it
	// cannot be read, only the commands of the built-in plugins are there.
	calls := withProject(context.Background(), projectHere(context.Background()))
	served, err := projectOf(calls).commands()
	if unread := projectOf(calls).unread; unread != nil {
		fmt.Fprintf(os.Stderr, "charly: only the built-in commands are here, because the project cannot be read: %v\n", unread)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "charly: %v\n", err)
		return 1
	}
	var commands map[string]pluginCommand
	cli.Plugins, commands = pluginCommands(served)

	ctx := kong.Parse(&cli,
		kong.Name("charly"),
		kong.Description("OpenCharly — The hive coding tool."),
		kong.UsageOnError(),
		kong.Help(commandHelp(commands)),
		kong.Exit(exit),
	)

	// After the parse, so that help and a bad flag are answered here, and before the command touches this host.
	if shouldReexecForHost(&cli, ctx.Command()) {
		controllerBin, err := activeCharlyBinary()
		if err != nil {
			fmt.Fprintf(os.Stderr, "charly: --host %q: resolve active controller: %v\n", cli.Host, err)
			return 2
		}
		wantTTY := term.IsTerminal(int(os.Stdin.Fd()))
		return hostenv.ReexecOverSSH(cli.Host, cli.HostIdentityFile, cli.HostOption, controllerBin, CharlyVersion(), wantTTY)
	}

	if unreachable != nil {
		fmt.Fprintf(os.Stderr, "charly: %v\n", unreachable)
		return 1
	}

	// Remove the temporary files that a killed charly left behind (spec proc SweepStaleTemps).
	proc.SweepStaleTemps()

	if command, ok := typedCommand(ctx.Command(), commands); ok {
		err = dispatchCommand(calls, command, cli.Format)
	} else {
		err = ctx.Run()
	}
	// A command says its exit status by an *exitcode.ExitCodeError. Any other error ends charly with 1.
	if err != nil {
		if ece, ok := errors.AsType[*exitcode.ExitCodeError](err); ok && ece.Code != 0 {
			fmt.Fprintln(os.Stderr, err)
			return ece.Code
		}
	}
	ctx.FatalIfErrorf(err)
	return 0
}
