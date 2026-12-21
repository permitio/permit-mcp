// Command permit-mcp will be the Permit.io MCP server. It does not serve MCP yet: its one
// command, version, prints the version of the build.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
)

const usage = `usage: permit-mcp version

permit-mcp 2.0 is a work in progress and does not serve MCP yet.
`

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run runs the command that args names and returns the exit code of the process.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "version" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if _, err := fmt.Fprintf(
		stdout,
		"permit-mcp %s\n",
		version(debug.ReadBuildInfo()),
	); err != nil {
		fmt.Fprintf(stderr, "permit-mcp: writing the version: %v\n", err)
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
