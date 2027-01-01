// Command permit-mcp is the Permit.io MCP server. It serves MCP over HTTP to callers who sign in,
// or over stdio to the one client that starts it.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

const usage = `usage: permit-mcp <command>

commands:
  http     serve MCP over HTTP to callers who sign in
  stdio    serve MCP over stdin and stdout to one client, with a Permit API key
  version  print the version of the build

The settings are environment variables; docs/operating.md lists them.
`

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

func main() {
	getenv := config.Getenv(os.LookupEnv)
	os.Exit(run(untilSignal(), os.Args[1:], getenv, os.Stdin, os.Stdout, os.Stderr))
}

// untilSignal returns a context that ends with the first SIGTERM, which is how a container is
// stopped, or SIGINT, which is how a terminal stops a command. A second one ends the process at
// once.
func untilSignal() context.Context {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	return ctx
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
	// No secret of the settings gets through it, in a log or in an error.
	out := logging.NewOutput(stderr)
	if len(args) != 1 {
		fmt.Fprint(out, usage)
		return exitUsage
	}
	var err error
	switch args[0] {
	case "http":
		err = serveHTTP(ctx, getenv, out, machineNetwork())
	case "stdio":
		// The client gets the log over a pipe. When it does not read that, its calls go on.
		queue := logging.NewQueue(stderr)
		defer queue.Close()
		out = logging.NewOutput(queue)
		err = serveStdio(ctx, getenv, stdin, stdout, out)
	case "version":
		_, err = fmt.Fprintf(stdout, "permit-mcp %s\n", version(debug.ReadBuildInfo()))
	default:
		fmt.Fprint(out, usage)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(out, "permit-mcp: %v\n", err)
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
