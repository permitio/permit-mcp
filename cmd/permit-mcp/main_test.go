package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
)

// TestBinary builds the command and runs it as a user does, so that the exit codes and the
// streams are those of the process.
func TestBinary(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "permit-mcp")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".").
		CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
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
		{name: "no command", wantCode: 2, wantStdout: `^$`, wantStderr: `does not serve MCP yet`},
		{
			name: "unknown command", args: []string{"serve"}, wantCode: 2,
			wantStdout: `^$`, wantStderr: `^usage: permit-mcp version\n`,
		},
		{
			name: "extra argument", args: []string{"version", "x"}, wantCode: 2,
			wantStdout: `^$`, wantStderr: `^usage: permit-mcp version\n`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := exec.CommandContext(t.Context(), binary, tt.args...)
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

func TestRun(t *testing.T) {
	var stdout, stderr strings.Builder
	if code := run([]string{"version"}, &stdout, &stderr); code != exitOK {
		t.Errorf("run(version) = %d, want %d", code, exitOK)
	}
	if !strings.HasPrefix(stdout.String(), "permit-mcp ") || stderr.Len() > 0 {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}

	if code := run(nil, &stdout, &stderr); code != exitUsage || stderr.String() != usage {
		t.Errorf(
			"run() = %d with stderr %q, want %d and the usage",
			code,
			stderr.String(),
			exitUsage,
		)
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
	if code := run([]string{"version"}, closed, &stderr); code != exitFailed {
		t.Errorf("run(version) = %d, want %d", code, exitFailed)
	}
	if !strings.Contains(stderr.String(), "writing the version") {
		t.Errorf("stderr %q does not say what failed", stderr.String())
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
