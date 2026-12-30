// Command run measures how a model chooses among the tools of this server, compared with one tool
// for each operation of the Permit API. It calls a model, which costs money: see CONTRIBUTING.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/permitio/permit-mcp/v2/internal/eval"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// keyVariable holds the key of the model API. It is read from nowhere else.
const keyVariable = "ANTHROPIC_API_KEY"

// modelURL is where the model API is. It is a variable for the tests only: no flag and no
// environment variable sets it, so that the key cannot be sent elsewhere.
var modelURL = eval.ClaudeURL

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// A second signal ends the process.
	context.AfterFunc(ctx, stop)
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// names splits a list of names at its commas.
func names(list string) []string {
	return strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' })
}

// run runs the command and returns its exit code: 2 for a command that cannot be run, and 1 for a
// run that did not finish.
func run(
	ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer,
) int {
	key := logging.NewSecret(getenv(keyVariable))
	out, errOut := logging.NewOutput(stdout), logging.NewOutput(stderr)
	out.Hide(key)
	errOut.Hide(key)
	complain := func(code int, format string, a ...any) int {
		fmt.Fprintf(errOut, "eval: "+format+"\n", a...)
		return code
	}

	var settings eval.Settings
	flags := flag.NewFlagSet("eval", flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.StringVar(&settings.Model, "model", "claude-opus-5-6", "the model to measure")
	flags.StringVar(&settings.Effort, "effort", "medium",
		"how hard the model is asked to work; empty leaves it to the model")
	flags.IntVar(&settings.Runs, "runs", 3, "how often each task runs on each of its surfaces")
	flags.Float64Var(&settings.MaxUSD, "max-usd", 0,
		"the most that the run may cost, in USD; a run that calls a model needs it")
	dryRun := flags.Bool("dry-run", false, "print the estimate and call no model")
	reportFile := flags.String("report", "", "write the whole report, as JSON, to this file")
	tasks := flags.String("tasks", "",
		"the ids of the tasks to run, or the names of their groups, separated by commas")
	surfaces := flags.String("surfaces", "", "the surfaces to run them on, separated by commas")
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		return 2
	case flags.NArg() > 0:
		return complain(2, "there is no argument %q", flags.Arg(0))
	case !*dryRun && key.Reveal() == "":
		return complain(2, "set %s, or use -dry-run for the estimate only", keyVariable)
	// Nobody spends money by leaving a flag out.
	case !*dryRun && !(settings.MaxUSD > 0):
		return complain(2, "say what the run may cost with -max-usd; -dry-run shows the estimate")
	// It can be the report of a run that was paid for.
	case !*dryRun && exists(*reportFile):
		return complain(2, "%s is there already: move it, or give -report another name",
			*reportFile)
	}
	settings.Tasks, settings.Surfaces = names(*tasks), names(*surfaces)
	save := func(report eval.Report) error { return writeReport(*reportFile, key, report) }
	if *reportFile != "" {
		settings.Keep = func(report eval.Report) {
			if err := save(report); err != nil {
				complain(1, "writing the report: %v", err)
			}
		}
	}

	evaluation, err := eval.Prepare(ctx, settings)
	if err != nil {
		return complain(1, "%v", err)
	}
	defer evaluation.Close()
	if *dryRun {
		fmt.Fprint(out, evaluation.Estimate())
		return 0
	}
	// The file is made before the run, so that no money is spent on a report that has no place.
	if *reportFile != "" {
		if err := save(eval.Report{Stopped: "the run did not end"}); err != nil {
			return complain(1, "%v", err)
		}
	}
	fmt.Fprintf(errOut, "%s\n", evaluation.Estimate())
	report := evaluation.Run(ctx, eval.ModelAPI{URL: modelURL, Key: key}, errOut)
	fmt.Fprint(out, eval.Markdown(report))

	code := 0
	switch {
	case report.Stopped != "":
		code = 1
	case !slices.ContainsFunc(report.Trials, ended):
		code = complain(1, "no trial ended, so nothing was measured")
	}
	if *reportFile != "" {
		if err := save(report); err != nil {
			code = complain(1, "writing the report: %v", err)
		}
	}
	if err := evaluation.StandInError(); err != nil {
		complain(code, "warning: the server asked the stand-ins what they did not expect: %v", err)
	}
	return code
}

// ended says that the trial has an outcome that measures something.
func ended(trial eval.Trial) bool { return trial.Outcome != eval.Failed }

// exists says that there is a file at path.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeReport writes the report to path. It replaces the file in one step, so that a process that
// is killed while it writes leaves the report as it was.
func writeReport(path string, key logging.Secret, report eval.Report) error {
	file, err := os.Create(path + ".tmp") //nolint:gosec // G304: the path is that of -report
	if err != nil {
		return err
	}
	// Answers and errors of the model API are in the report.
	out := logging.NewOutput(file)
	out.Hide(key)
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(report), file.Close()); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
