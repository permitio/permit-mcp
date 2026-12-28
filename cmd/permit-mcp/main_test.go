package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/config"
)

// build builds the command and returns the path of the binary.
func build(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "permit-mcp")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").
		CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return binary
}

// TestBinary builds the command and runs it as a user does, so that the exit codes and the
// streams are those of the process.
func TestBinary(t *testing.T) {
	binary := build(t)
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "version",
			args:       []string{"version"},
			wantStdout: `^permit-mcp \S+\n$`,
			wantStderr: `^$`,
		},
		{
			name: "no command", wantCode: 2,
			wantStdout: `^$`, wantStderr: `^usage: permit-mcp <command>\n`,
		},
		{
			name: "no settings", args: []string{"http"}, wantCode: 1,
			wantStdout: `^$`, wantStderr: `PERMIT_MCP_URL is not set\n`,
		},
		{
			name: "unknown command", args: []string{"serve"}, wantCode: 2,
			wantStdout: `^$`, wantStderr: `^usage: permit-mcp <command>\n`,
		},
		{
			name: "extra argument", args: []string{"version", "x"}, wantCode: 2,
			wantStdout: `^$`, wantStderr: `^usage: permit-mcp <command>\n`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := exec.CommandContext(t.Context(), binary, tt.args...)
			cmd.Env = []string{} // no variable of the developer reaches the server
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatal(err)
			}
			if got := cmd.ProcessState.ExitCode(); got != tt.wantCode {
				t.Errorf("exit code %d, want %d", got, tt.wantCode)
			}
			if !regexp.MustCompile(tt.wantStdout).Match(stdout.Bytes()) {
				t.Errorf("stdout %q does not match %q", stdout.String(), tt.wantStdout)
			}
			if !regexp.MustCompile(tt.wantStderr).Match(stderr.Bytes()) {
				t.Errorf("stderr %q does not match %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

// TestStdioOutlivesItsClient has a client that is gone before its calls have ended. A write to the
// real stdout, when nobody reads it, ends a process by SIGPIPE unless it handles that, and calls
// that still run then leave no audit record.
//
// It is not parallel, because no other process may be started while it runs. Until a new process
// executes its program, it has a copy of each open file of this one, such as the end of stdout that
// this test closes, and a write to stdout succeeds for as long as that is open.
func TestStdioOutlivesItsClient(t *testing.T) {
	const calls = 3
	reached, gone := make(chan struct{}, calls), make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached <- struct{}{} // Each call sends one request, as that one is refused.
		<-gone
		w.WriteHeader(http.StatusForbidden)
	}))
	defer api.Close()

	cmd := exec.CommandContext(t.Context(), build(t), "stdio")
	cmd.Env = []string{
		config.APIKey + "=" + testAPIKey, config.APIURL + "=" + api.URL,
		config.PDPURL + "=" + api.URL,
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for id := range calls {
		_, err = fmt.Fprintf(stdin, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{`+
			`"name":"whoami","arguments":{},"_meta":{`+
			`"io.modelcontextprotocol/protocolVersion":"2026-07-28",`+
			`"io.modelcontextprotocol/clientCapabilities":{}}}}`+"\n", id)
		if err != nil {
			t.Fatal(err)
		}
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	for range calls {
		select {
		case <-reached:
		case err = <-ended:
			t.Fatalf("the command ended with %v before each call had reached the API: %s",
				err, stderr.String())
		}
	}
	for _, pipe := range []io.Closer{stdin, stdout} {
		if err = pipe.Close(); err != nil {
			t.Fatal(err)
		}
	}
	close(gone)
	err = <-ended
	records := strings.Count(stderr.String(), `msg="tool call"`)
	if cmd.ProcessState.ExitCode() != exitFailed || records != calls {
		t.Errorf("the command ended with %v and %d records of %d calls: %s",
			err, records, calls, stderr.String())
	}
}

func TestRun(t *testing.T) {
	var stdout, stderr strings.Builder
	code := run(t.Context(), []string{"version"}, nil, nil, &stdout, &stderr)
	if code != exitOK || !strings.HasPrefix(stdout.String(), "permit-mcp ") || stderr.Len() > 0 {
		t.Errorf("run(version) = %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}

	code = run(t.Context(), nil, nil, nil, &stdout, &stderr)
	if code != exitUsage || stderr.String() != usage {
		t.Errorf("run() = %d, stderr %q, want %d and the usage", code, stderr.String(), exitUsage)
	}
}

func TestRunReportsAFailedWrite(t *testing.T) {
	closed, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	code := run(t.Context(), []string{"version"}, nil, nil, closed, &stderr)
	if code != exitFailed || !strings.Contains(stderr.String(), "permit-mcp: write ") {
		t.Errorf("run(version) = %d, stderr %q, want %d and what failed",
			code, stderr.String(), exitFailed)
	}
}

func TestVersion(t *testing.T) {
	tests := []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{
			name: "a release",
			info: &debug.BuildInfo{Main: debug.Module{Version: "v2.0.0"}},
			ok:   true,
			want: "v2.0.0",
		},
		{name: "no version", info: &debug.BuildInfo{}, ok: true, want: "(unknown)"},
		{name: "no build information", want: "(unknown)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := version(tt.info, tt.ok); got != tt.want {
				t.Errorf("version() = %q, want %q", got, tt.want)
			}
		})
	}
}
