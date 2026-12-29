package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// buildServer builds the server of the repository, which the helper starts.
func buildServer(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "permit-mcp")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./cmd/permit-mcp")
	build.Dir = "../../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the server: %v\n%s", err, out)
	}
	return binary
}

// The test binary is the command that the helper runs, when this variable is set.
const actAsClient = "CONFORMANCEPEERS_TEST_CLIENT"

func TestMain(m *testing.M) {
	if os.Getenv(actAsClient) != "" {
		os.Exit(client(os.Args[1], os.Args[2:]))
	}
	os.Exit(m.Run())
}

// post sends a call of whoami without a token, with header set to value when there is one.
func post(url, header, value string) (int, string, error) {
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call",` +
		`"params":{"name":"whoami","arguments":{}}}`
	//nolint:gosec // G704: the URL is that of the proxy of the helper.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url,
		strings.NewReader(call))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	switch header {
	case "Host":
		req.Host = value
	case "Origin":
		req.Header.Set(header, value)
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: as above.
	if err != nil {
		return 0, "", err
	}
	body, err := io.ReadAll(res.Body)
	return res.StatusCode, string(body), errors.Join(err, res.Body.Close())
}

// client stands in for the suite: it calls whoami twice without a token, as the suite does, and
// sends what the suite sends to try DNS rebinding, which has to reach the server as it was sent.
func client(url string, args []string) int {
	for range 2 {
		_, body, err := post(url, "", "")
		if err != nil {
			return 71
		}
		_, _ = fmt.Println(body)
	}
	rebound := map[string]string{"Host": "evil.test", "Origin": "http://evil.test"}
	for header, value := range rebound {
		status, _, err := post(url, header, value)
		if err != nil || status != http.StatusForbidden {
			_, _ = fmt.Fprintf(os.Stderr, "%s %s: status %d, %v\n", header, value, status, err)
			return 73
		}
	}
	if len(args) > 0 && args[0] == "fail" {
		return 1
	}
	return 0
}

// helper runs the helper with the built server and this test binary as the command.
func helper(t *testing.T, server string, args ...string) (int, string, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	t.Setenv(actAsClient, "yes")
	code := run(t.Context(), append([]string{"-server", server, "--", self, "{url}"}, args...),
		&stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestTheCommandCallsTheServerAsMembers(t *testing.T) {
	server := buildServer(t)

	// A variable of the server in the environment of the caller does not reach the server.
	t.Setenv("PERMIT_API_KEY", "permit_key_FAKE")
	code, stdout, stderr := helper(t, server)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// Every request signs in a member of its own, who is who the tool answers for.
	for _, want := range []string{
		`"acting_as":"member"`, "conformance-1@permit.test", "conformance-2@permit.test",
		`"key":"shop"`, `"key":"dev"`,
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("no %s in:\n%s", want, stdout)
		}
	}
}

func TestTheExitCodeOfTheCommandIsKept(t *testing.T) {
	code, _, stderr := helper(t, buildServer(t), "fail")
	if code != 1 {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

// TestThePermitAPITakesItsOwnTokensOnly checks the stand-in: a server that passed the token of its
// caller on, which it must never do, would get nothing from it.
func TestThePermitAPITakesItsOwnTokensOnly(t *testing.T) {
	p, err := newPeers()
	if err != nil {
		t.Fatal(err)
	}
	p.endpoint = "http://127.0.0.1/mcp"
	for _, path := range []string{
		"/v2/members/me", "/v2/orgs", "/v2/orgs/active/org", "/v2/projects", "/v2/projects/x/envs",
	} {
		for aud, want := range map[string]int{
			audience: http.StatusOK, p.endpoint: http.StatusUnauthorized,
		} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+p.token("conformance-1", aud, "client"))
			answer := httptest.NewRecorder()
			p.handler().ServeHTTP(answer, req)
			if answer.Code != want {
				t.Errorf("%s with a token for %s: status %d, want %d", path, aud, answer.Code, want)
			}
		}
	}
}

// script writes a program that stands in for the server.
func script(t *testing.T, lines string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+lines), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// listens is what a stand-in for the server does to say that it listens.
const listens = `echo '{"msg":"serving MCP over HTTP","address":"127.0.0.1:1"}'` + "\n"

// TestAPanicIsNoRun has a server that panics during the run. The suite only sees a failed scenario
// then, which may be one that is expected to fail.
func TestAPanicIsNoRun(t *testing.T) {
	for name, line := range map[string]string{
		"of a method":  `{"level":"ERROR","msg":"server: a method panicked"}`,
		"of a request": `http: panic serving 127.0.0.1:2: planted`,
	} {
		t.Run(name, func(t *testing.T) {
			server := script(t, "echo '"+line+"' >&2\n"+listens+"exec sleep 60\n")
			var stdout, stderr strings.Builder
			code := run(t.Context(), []string{"-server", server, "--", "true"}, &stdout, &stderr)
			if code != exitNotRun || !strings.Contains(stderr.String(), line) {
				t.Errorf("exit %d: %s", code, stderr.String())
			}
		})
	}
}

// TestAServerThatEndsIsNoRun has a server that ends by itself during the run, and the command ends
// once it has. A program that it started holds its output for as long as the command runs.
func TestAServerThatEndsIsNoRun(t *testing.T) {
	for end, want := range map[string]string{
		"exit 3":        "exit status 3",
		"kill -TERM $$": "signal: ",
	} {
		t.Run(end, func(t *testing.T) {
			dir := t.TempDir()
			// Each is open for as long as the server or the command runs.
			serving, running := filepath.Join(dir, "serving"), filepath.Join(dir, "running")
			for _, path := range []string{serving, running} {
				if err := syscall.Mkfifo(path, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			server := script(t, listens+"cat '"+running+"' &\nexec 3>'"+serving+"'\n"+end+"\n")
			command := "exec 3>'" + running + "'; cat '" + serving + "'"
			var stdout, stderr strings.Builder
			code := run(t.Context(), []string{"-server", server, "--", "sh", "-c", command},
				&stdout, &stderr)
			if code != exitNotRun || !strings.Contains(stderr.String(), "during the run ("+want) {
				t.Errorf("exit %d: %s", code, stderr.String())
			}
		})
	}
}

// TestEndedEarly has what the runs above cannot decide: whether the server was waited for before
// the kill. Without that, the kill still finds one that has ended.
func TestEndedEarly(t *testing.T) {
	for _, tt := range []struct {
		end    string
		killed error
		want   bool
	}{
		{"exit 3", nil, true},
		{"kill -TERM $$", nil, true},
		{"kill -KILL $$", os.ErrProcessDone, true},
		{"kill -KILL $$", nil, false},
	} {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", tt.end)
		if err := cmd.Run(); err == nil {
			t.Fatalf("%s: the process ended well", tt.end)
		}
		if got := endedEarly(tt.killed, cmd.ProcessState); got != tt.want {
			t.Errorf("%s, then %v: %t, want %t", tt.end, tt.killed, got, tt.want)
		}
	}
}

// TestAStoppedRunIsNoRun stops the run once the command runs, which ends the server too.
func TestAStoppedRunIsNoRun(t *testing.T) {
	running := filepath.Join(t.TempDir(), "running")
	if err := syscall.Mkfifo(running, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancelCause(t.Context())
	go func() {
		f, err := os.Open(running) // It waits for the command.
		stop(errors.Join(errors.New("planted"), err, f.Close()))
	}()
	server := script(t, listens+"exec sleep 60\n")
	var stdout, stderr strings.Builder
	command := "exec 3>'" + running + "'; exec sleep 60"
	code := run(ctx, []string{"-server", server, "--", "sh", "-c", command}, &stdout, &stderr)
	if code != exitNotRun || !strings.Contains(stderr.String(), "the run was stopped: planted") {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}

func TestNoRun(t *testing.T) {
	broken := script(t, "echo planted >&2\nexit 3\n")
	missing := filepath.Join(t.TempDir(), "missing")
	for name, args := range map[string][]string{
		"no arguments":       {},
		"no command":         {"-server", broken},
		"no server":          {"--", "true"},
		"an unknown flag":    {"-nope"},
		"a missing server":   {"-server", missing, "--", "true"},
		"a missing command":  {"-server", script(t, listens+"exec sleep 60\n"), "--", missing},
		"a server that ends": {"-server", broken, "--", "true"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := run(t.Context(), args, &stdout, &stderr); code != exitNotRun {
				t.Errorf("exit %d: %s", code, stderr.String())
			}
		})
	}
}
