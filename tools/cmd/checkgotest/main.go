// Command checkgotest reads go test -json output on stdin, prints the test output, and fails a run
// that did less than it should: go test reports a skipped test, and a module without tests, as ok.
//
// Exit codes:
//
//	0  tests ran and every one passed
//	1  a test failed or skipped, or a package failed to build or run
//	2  no test ran, or the input is not go test -json output
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	exitPassed    = 0
	exitFailed    = 1
	exitDidNotRun = 2
)

// maxLineBytes bounds one line of the input, which holds one line of test output.
const maxLineBytes = 16 << 20

func main() {
	os.Exit(check(os.Stdin, os.Stdout))
}

// testEvent is the part of a go test -json event (go doc test2json) that check reads.
type testEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// check echoes the test output of the events on input and returns the exit code for them.
func check(input io.Reader, output io.Writer) int {
	passed, malformed := 0, 0
	var failed, skipped, failedPackages []string
	scanner := bufio.NewScanner(input)
	scanner.Buffer(nil, maxLineBytes)
	for scanner.Scan() {
		var event testEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			fmt.Fprintf(output, "%s\n", scanner.Bytes())
			malformed++
			continue
		}
		fmt.Fprint(output, event.Output)
		name := event.Package + " " + event.Test
		switch {
		case event.Test == "" && event.Action == "fail":
			failedPackages = append(failedPackages, event.Package)
		case event.Test == "":
		case event.Action == "pass":
			passed++
		case event.Action == "fail":
			failed = append(failed, name)
		case event.Action == "skip":
			skipped = append(skipped, name)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(output, "checkgotest: DID NOT RUN: reading the input: %v\n", err)
		return exitDidNotRun
	}

	fmt.Fprintf(output, "checkgotest: %d passed, %d failed, %d skipped\n",
		passed, len(failed), len(skipped))
	report(output, "tests failed", failed)
	report(output, "packages failed to build or run", failedPackages)
	report(output, "tests skipped, which no test may do", skipped)
	switch {
	case len(failed)+len(failedPackages)+len(skipped) > 0:
		return exitFailed
	case malformed > 0:
		fmt.Fprintf(output, "checkgotest: DID NOT RUN: %d lines are not go test -json events\n",
			malformed)
		return exitDidNotRun
	case passed == 0:
		fmt.Fprintln(output, "checkgotest: DID NOT RUN: no test ran")
		return exitDidNotRun
	default:
		return exitPassed
	}
}

// report prints the names under a heading, or nothing when there are none.
func report(output io.Writer, heading string, names []string) {
	if len(names) > 0 {
		fmt.Fprintf(output, "checkgotest: %s:\n    %s\n", heading, strings.Join(names, "\n    "))
	}
}
