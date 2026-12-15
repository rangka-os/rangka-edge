package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// stopCtx ends serve and run beside SIGINT and SIGTERM: the Windows service manager's stop request.
var stopCtx = context.Background()

// defaultServiceName is the name `service install` registers.
const defaultServiceName = "rangka-edge"

// serviceRestartCode is the exit code the service reports when a self-update asked for a restart: the service is
// installed with "restart on failure", so the service manager starts the new binary (Windows has no exec in place,
// and a process the agent starts itself would not be the service).
const serviceRestartCode = 3

// serviceCmd is `rangka-edge service install|uninstall|start|stop|status [--name rangka-edge] [--no-start]
// [-- serve flags]`: rangka-edge serve as a Windows service that starts with the computer and restarts on failure.
func (c *cli) serviceCmd() func([]string) int {
	name := c.fs.String("name", defaultServiceName, "service name")
	noStart := c.fs.Bool("no-start", false, "install: do not start the service now")
	return func(args []string) int {
		if len(args) == 0 {
			return c.usage("want install, uninstall, start, stop or status")
		}
		sub, rest := args[0], args[1:]
		var serveArgs []string
		if i := slices.Index(rest, "--"); i >= 0 {
			rest, serveArgs = rest[:i], rest[i+1:]
		}
		pos, err := parseInterleaved(c.fs, rest)
		if err != nil {
			return 2
		}
		if len(pos) > 0 {
			return c.usage("unexpected %q (serve flags go after --)", pos[0])
		}
		if sub != "install" && len(serveArgs) > 0 {
			return c.usage("serve flags (after --) are for install only")
		}
		switch sub {
		case "install":
			dir, err := dataDir(*c.dirFlag)
			if err != nil {
				return c.fail("%v", err)
			}
			svcArgs, err := serviceArgs(dir, serveArgs)
			if err != nil {
				return c.usage("%v", err)
			}
			exe, err := exePath()
			if err != nil {
				return c.fail("%v", err)
			}
			if err := installService(*name, exe, svcArgs); err != nil {
				return c.fail("%v", err)
			}
			fmt.Fprintf(c.stdout, "installed service %s: %s %s\n", *name, exe, strings.Join(svcArgs, " "))
			if *noStart {
				return 0
			}
			if err := startService(*name); err != nil {
				return c.fail("installed, but did not start: %v", err)
			}
			fmt.Fprintf(c.stdout, "started; log in %s\n", filepath.Join(dir, serviceLogName))
		case "uninstall":
			if err := uninstallService(*name); err != nil {
				return c.fail("%v", err)
			}
			fmt.Fprintf(c.stdout, "removed service %s\n", *name)
		case "start":
			if err := startService(*name); err != nil {
				return c.fail("%v", err)
			}
			fmt.Fprintf(c.stdout, "started %s\n", *name)
		case "stop":
			if err := stopService(*name); err != nil {
				return c.fail("%v", err)
			}
			fmt.Fprintf(c.stdout, "stopped %s\n", *name)
		case "status":
			st, err := serviceStatus(*name)
			if err != nil {
				return c.fail("%v", err)
			}
			fmt.Fprintf(c.stdout, "%s: %s\n", *name, st)
		default:
			return c.usage("unknown subcommand %q (install, uninstall, start, stop, status)", sub)
		}
		return 0
	}
}

// serviceLogName is the file in the data directory the service writes its output to (a service has no console).
const serviceLogName = "service.log"

// serviceArgs is the command line the service runs: serve with the data directory made absolute (the service runs as
// another account, whose own config directory is not this user's) and the serve flags, checked now so a typo fails
// the install and not every start.
func serviceArgs(dir string, serveArgs []string) ([]string, error) {
	for _, a := range serveArgs {
		if a == "--dir" || a == "-dir" || strings.HasPrefix(a, "--dir=") || strings.HasPrefix(a, "-dir=") {
			return nil, fmt.Errorf("put --dir before --, not among the serve flags")
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	fs := flag.NewFlagSet("rangka-edge serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sc := &cli{fs: fs, dirFlag: fs.String("dir", "", "")}
	sc.serve()
	if err := fs.Parse(serveArgs); err != nil {
		return nil, fmt.Errorf("serve flags: %v", err)
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("serve flags: unexpected %q", fs.Arg(0))
	}
	return append([]string{"serve", "--dir", abs}, serveArgs...), nil
}
