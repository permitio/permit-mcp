package main

import (
	"bufio"
	"bytes"
	"encoding/json"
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
	"syscall"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/config"
)

// build builds the command, with the flags for go build, and returns the path of the binary.
func build(t *testing.T, flags ...string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "permit-mcp")
	args := append([]string{"build", "-o", binary}, flags...)
	if out, err := exec.CommandContext(t.Context(), "go", append(args, ".")...).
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

// TestStdioOutlivesItsClient has a client that does not read the answer to its call. A write to the
// real stdout, when nobody reads it, ends a process by SIGPIPE unless it handles that, and calls
// that still run then leave no audit records. The client sends no second call, as the answer to the
// first one can end the server before that is read.
//
// It is not parallel, because no other process may be started while it runs. Until a new process
// executes its program, it has a copy of each open file of this one, such as the end of stdout that
// this test closes, and a write to stdout succeeds for as long as that is open.
func TestStdioOutlivesItsClient(t *testing.T) {
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` +
		`"name":"whoami","arguments":{},"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}` + "\n"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer api.Close()

	cmd := exec.CommandContext(t.Context(), build(t), "stdio")
	cmd.Env = []string{
		config.APIKey + "=" + testAPIKey, config.APIURL + "=" + api.URL,
		config.PDPURL + "=" + api.URL,
	}
	reader, stdout, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(call), stdout, &stderr
	err = cmd.Run()
	records := strings.Count(stderr.String(), `msg="tool call"`)
	if cmd.ProcessState.ExitCode() != exitFailed || records != 1 {
		t.Errorf("the command ended with %v and left %d records of the call: %s",
			err, records, &stderr)
	}
}

// TestASignalEndsTheServer checks that the process is not ended by the signal itself, so that the
// calls in flight leave their audit records.
func TestASignalEndsTheServer(t *testing.T) {
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	binary := build(t)
	for _, sent := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sent.String(), func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), binary, "stdio")
			cmd.Env = []string{config.APIKey + "=" + testAPIKey}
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
			if _, err = io.WriteString(stdin, ping); err != nil {
				t.Fatal(err)
			}
			if _, err = bufio.NewReader(stdout).ReadString('\n'); err != nil { // It serves now.
				t.Fatal(err)
			}
			if err = cmd.Process.Signal(sent); err != nil {
				t.Fatal(err)
			}
			if err = cmd.Wait(); err != nil {
				t.Errorf("the command ended with %v", err)
			}
		})
	}
}

// TestASecondSignalEndsTheProcess runs itself as a process that has more to do after the first one.
func TestASecondSignalEndsTheProcess(t *testing.T) {
	const child = "PERMIT_MCP_TEST_CHILD"
	if os.Getenv(child) != "" {
		ctx := untilSignal()
		fmt.Println("ready")
		<-ctx.Done()
		time.Sleep(time.Minute) // This only ends a test that would hang.
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), child+"=yes")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, readErr := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		t.Fatalf("the process wrote %q, %v", line, readErr)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	// Nothing shows when the process has handled the first signal, so it gets more until it ends.
	signals := 0
	for cmd.Process.Signal(syscall.SIGTERM) == nil {
		signals++
	}
	if err = <-ended; cmd.ProcessState.ExitCode() != -1 {
		t.Errorf("the process ended with %v after %d signals, and by none", err, signals)
	}
}

// TestDocsThatCannotBeReadStopTheStart builds the command with another file in place of the one
// that says from which day the docs are.
func TestDocsThatCannotBeReadStopTheStart(t *testing.T) {
	about, err := filepath.Abs("../../internal/docs/content/about.json")
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	broken, overlay := filepath.Join(folder, "about.json"), filepath.Join(folder, "overlay.json")
	replace, err := json.Marshal(map[string]any{"Replace": map[string]string{about: broken}})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{broken: []byte(`{"pages": 1}`), overlay: replace} {
		if err = os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	binary := build(t, "-overlay", overlay)
	settings := newIssuer(t, machineNetwork()).settings()
	settings[config.APIKey] = testAPIKey
	for command, unset := range map[string]string{"http": config.APIKey, "stdio": ""} {
		t.Run(command, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), binary, command)
			for name, value := range settings {
				if name != unset {
					cmd.Env = append(cmd.Env, name+"="+value)
				}
			}
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			// A server that starts all the same says so first, and then goes on.
			said, err := bufio.NewReader(stderr).ReadString('\n')
			if want := "permit-mcp: docs: about.json: "; !strings.HasPrefix(said, want) {
				t.Fatalf("the command says %q (%v), want %q", said, err, want)
			}
			if err = cmd.Wait(); cmd.ProcessState.ExitCode() != exitFailed {
				t.Errorf("the command ended with %v", err)
			}
		})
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
