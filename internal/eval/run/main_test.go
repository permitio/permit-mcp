package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/eval"
)

// fakeKey is not a key of any service.
const fakeKey = "permit_key_FAKE_model_api"

// oneTask is the id of a task of the set.
func oneTask(t *testing.T) string {
	t.Helper()
	tasks, err := eval.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	return tasks[0].ID
}

// fakeModel points the run at a stand-in of the model API, which answers each message with status
// and body, and returns the count of the requests.
func fakeModel(t *testing.T, status int, body string) *atomic.Int32 {
	t.Helper()
	requests := new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/v1/messages/count_tokens" {
			_, _ = io.WriteString(w, `{"input_tokens": 100}`)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	old := modelURL
	modelURL = server.URL
	t.Cleanup(func() { modelURL = old })
	return requests
}

const answer = `{"content": [{"type": "text", "text": "Nothing to do."}],
	"stop_reason": "end_turn", "usage": {"input_tokens": 100, "output_tokens": 10}}`

// ran is what a command wrote and ended with.
type ran struct {
	code           int
	stdout, stderr string
}

// command runs the command with the key in the environment. It fails when the command asks for
// another variable.
func command(ctx context.Context, t *testing.T, key string, args ...string) ran {
	t.Helper()
	var stdout, stderr strings.Builder
	code := run(ctx, args, func(name string) string {
		if name != "ANTHROPIC_API_KEY" {
			t.Errorf("the command read %s", name)
		}
		return key
	}, &stdout, &stderr)
	return ran{code, stdout.String(), stderr.String()}
}

func TestTheKeyGoesToClaudeOnly(t *testing.T) {
	if modelURL != "https://api.anthropic.com" {
		t.Errorf("the model API is %s", modelURL)
	}
}

func TestDryRun(t *testing.T) {
	requests := fakeModel(t, http.StatusOK, answer)
	report := filepath.Join(t.TempDir(), "report.json")
	for key, bound := range map[string]string{"": "No bound", fakeKey: "Bound: $5.00"} {
		args := []string{"-dry-run", "-report", report}
		if key != "" {
			args = append(args, "-max-usd", "5")
		}
		got := command(t.Context(), t, key, args...)
		if got.code != 0 || !strings.Contains(got.stdout, "Estimate") ||
			!strings.Contains(got.stdout, "claude-opus-5-6, effort medium") ||
			!strings.Contains(got.stdout, "3 runs") ||
			!strings.Contains(got.stdout, bound) || got.stderr != "" {
			t.Errorf("the dry run gave %+v", got)
		}
		if strings.Contains(got.stdout+got.stderr, fakeKey) {
			t.Error("the key was written")
		}
	}
	if requests.Load() != 0 {
		t.Errorf("a dry run sent %d requests", requests.Load())
	}
	if _, err := os.Stat(report); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote a report: %v", err)
	}
}

func TestARun(t *testing.T) {
	requests := fakeModel(t, http.StatusOK, answer)
	file := filepath.Join(t.TempDir(), "report.json")
	got := command(t.Context(), t, fakeKey, "-max-usd", "5", "-tasks", oneTask(t), "-runs", "1",
		"-surfaces", "server, baseline", "-effort", "", "-report", file)
	if got.code != 0 || !strings.HasPrefix(got.stdout, "# Tool evaluation\n") ||
		strings.Contains(got.stdout, "Stopped") {
		t.Fatalf("the run gave %+v", got)
	}
	// The estimate comes before what the run says of its trials.
	estimate := strings.Index(got.stderr, "Estimate")
	trial := strings.Index(got.stderr, " run 1/1: ")
	if estimate < 0 || trial < estimate || strings.Contains(got.stderr, "Nothing to do") {
		t.Errorf("stderr is %s", got.stderr)
	}
	// Three counts and two trials.
	if requests.Load() != 5 {
		t.Errorf("the run sent %d requests", requests.Load())
	}
	written := readReport(t, file)
	if len(written.Trials) != 2 || written.Trials[0].Answer != "Nothing to do." ||
		written.Model != "claude-opus-5-6" {
		t.Errorf("the report is %+v", written)
	}
}

func readReport(t *testing.T, file string) eval.Report {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var report eval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

// TestTheKeyIsNeverWritten has an API whose errors and answers repeat the key.
func TestTheKeyIsNeverWritten(t *testing.T) {
	refusal := `{"type": "error", "error": {"type": "authentication_error",
		"message": "invalid x-api-key ` + fakeKey + `"}}`
	echo := strings.Replace(answer, "Nothing to do.", "Your key is "+fakeKey, 1)
	for name, tt := range map[string]struct {
		status int
		body   string
		code   int
	}{
		"an error":  {http.StatusUnauthorized, refusal, 1},
		"an answer": {http.StatusOK, echo, 0},
	} {
		fakeModel(t, tt.status, tt.body)
		file := filepath.Join(t.TempDir(), "report.json")
		got := command(t.Context(), t, fakeKey, "-max-usd", "5", "-tasks", oneTask(t),
			"-runs", "1", "-report", file)
		if got.code != tt.code {
			t.Errorf("%s: the run gave %+v", name, got)
		}
		written, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.stdout+got.stderr+string(written), fakeKey) {
			t.Errorf("%s: the key was written", name)
		}
		readReport(t, file)
	}
}

func TestTheBoundIsAnExitCode(t *testing.T) {
	requests := fakeModel(t, http.StatusOK, answer)
	file := filepath.Join(t.TempDir(), "report.json")
	got := command(t.Context(), t, fakeKey, "-max-usd", "0.001", "-report", file)
	if got.code != 1 || !strings.Contains(got.stdout, "- Stopped: ") {
		t.Errorf("the run gave %+v", got)
	}
	if report := readReport(t, file); report.Stopped == "" || len(report.Trials) != 0 {
		t.Errorf("the report is %+v", report)
	}
	// The counts, which cost nothing.
	if requests.Load() != 5 {
		t.Errorf("the run sent %d requests", requests.Load())
	}
}

func TestAnInterruptedRunIsReported(t *testing.T) {
	requests := fakeModel(t, http.StatusOK, answer)
	ctx, cancel := context.WithCancel(t.Context())
	var stdout strings.Builder
	file := filepath.Join(t.TempDir(), "report.json")
	var before eval.Report
	var kept []eval.Trial
	code := run(ctx, []string{"-max-usd", "5", "-report", file},
		func(string) string { return fakeKey },
		&stdout, writeFunc(func(p []byte) {
			if before.Stopped == "" {
				before = readReport(t, file)
			}
			// The first line of progress. A process that is killed here has the trial on disk.
			if strings.Contains(string(p), " run 1/3: ") {
				kept = readReport(t, file).Trials
				cancel()
			}
		}))
	if before.Stopped != "the run did not end" || len(before.Trials) != 0 {
		t.Errorf("before the first request, the report was %+v", before)
	}
	if len(kept) != 1 {
		t.Errorf("the report had %d trials when the first one ended", len(kept))
	}
	report := readReport(t, file)
	if code != 1 || report.Stopped != "the run was interrupted" || len(report.Trials) != 1 ||
		!strings.Contains(stdout.String(), "the run was interrupted") {
		t.Errorf("the run ended with %d and %+v", code, report)
	}
	if requests.Load() != 6 {
		t.Errorf("the run sent %d requests", requests.Load())
	}
}

type writeFunc func([]byte)

func (f writeFunc) Write(p []byte) (int, error) {
	f(p)
	return len(p), nil
}

func TestWhatTheCommandDoesNotTake(t *testing.T) {
	requests := fakeModel(t, http.StatusOK, answer)
	missing := filepath.Join(t.TempDir(), "no", "report.json")
	paid := filepath.Join(t.TempDir(), "paid.json")
	if err := os.WriteFile(paid, []byte("paid for"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		key  string
		args []string
		code int
		says string
	}{
		"no key":              {"", nil, 2, "ANTHROPIC_API_KEY"},
		"an unknown flag":     {fakeKey, []string{"-base-url", "x"}, 2, "base-url"},
		"an argument":         {fakeKey, []string{"now"}, 2, "now"},
		"help":                {"", []string{"-h"}, 0, "-max-usd"},
		"a run with no bound": {fakeKey, nil, 2, "-max-usd"},
		"a bound of nothing":  {fakeKey, []string{"-max-usd", "0"}, 2, "-max-usd"},
		"an unknown model": {
			fakeKey, []string{"-max-usd", "5", "-model", "claude-unknown"}, 1, "no price",
		},
		"an unknown task": {
			fakeKey, []string{"-max-usd", "5", "-tasks", "nothing"}, 1, "nothing",
		},
		"an unknown surface": {
			fakeKey, []string{"-max-usd", "5", "-surfaces", "nothing"}, 1, "nothing",
		},
		"a report that cannot be written": {
			fakeKey, []string{"-max-usd", "5", "-report", missing}, 1, "report.json",
		},
		"a report that is there": {
			fakeKey, []string{"-max-usd", "5", "-report", paid}, 2, "paid.json is there already",
		},
		"the key as a flag": {
			fakeKey, []string{"-max-usd", "5", "-model", fakeKey}, 1, "no price",
		},
	} {
		got := command(t.Context(), t, tt.key, tt.args...)
		if got.code != tt.code || !strings.Contains(got.stderr, tt.says) ||
			strings.Contains(got.stdout+got.stderr, fakeKey) {
			t.Errorf("%s gave %+v", name, got)
		}
	}
	if requests.Load() != 0 {
		t.Errorf("they sent %d requests", requests.Load())
	}
	if kept, err := os.ReadFile(paid); err != nil || string(kept) != "paid for" {
		t.Errorf("the report that was there is %q now: %v", kept, err)
	}
}

func TestARunInWhichNoTrialEndedFails(t *testing.T) {
	fakeModel(t, http.StatusRequestEntityTooLarge, `{}`)
	got := command(t.Context(), t, fakeKey, "-max-usd", "5", "-tasks", oneTask(t), "-runs", "1")
	if got.code != 1 || !strings.Contains(got.stderr, "no trial ended") {
		t.Errorf("the run gave %+v", got)
	}
}

func TestSplitTasks(t *testing.T) {
	for text, want := range map[string][]string{
		"": nil, " ": nil, "a": {"a"}, "a, b,,c ": {"a", "b", "c"},
	} {
		if got := names(text); !slices.Equal(got, want) {
			t.Errorf("%q gives %q, want %q", text, got, want)
		}
	}
}
