// Command permit-mcp is the Permit.io MCP server. It serves MCP over HTTP to callers who sign in,
// or over stdio to the one client that starts it.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
)

const usage = `usage: permit-mcp <command>

commands:
  http     serve MCP over HTTP to callers who sign in
  stdio    serve MCP over stdin and stdout to one client, with a Permit API key
  version  print the version of the build

The settings are environment variables; README.md lists them.
`

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

func main() {
	// SIGTERM is how a container is stopped, and SIGINT how a terminal stops a command.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// A second signal ends the process at once.
	context.AfterFunc(ctx, stop)
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

// run runs the command that args names until it is done or ctx ends, and returns the exit code of
// the process.
func run(
	ctx context.Context,
	args []string,
	getenv func(string) string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	if len(args) != 1 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	var err error
	switch args[0] {
	case "http":
		// The logs of a deployed server are read by programs.
		err = serveHTTP(ctx, getenv, slog.New(slog.NewJSONHandler(stderr, nil)))
	case "stdio":
		err = serveStdio(ctx, getenv, stdin, stdout, slog.New(slog.NewTextHandler(stderr, nil)))
	case "version":
		_, err = fmt.Fprintf(stdout, "permit-mcp %s\n", version(debug.ReadBuildInfo()))
	default:
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(stderr, "permit-mcp: %v\n", err)
		return exitFailed
	}
	return exitOK
}

// version returns the module version that the go command recorded in the binary: the release for
// go install, and a version derived from the commit for go build in a checkout.
func version(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return "(unknown)"
	}
	return info.Main.Version
}
