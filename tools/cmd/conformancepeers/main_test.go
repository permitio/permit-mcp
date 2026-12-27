package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestNoRun(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(
		broken,
		[]byte("#!/bin/sh\necho planted >&2\nexit 3\n"),
		0o700,
	); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"no arguments":       {},
		"no command":         {"-server", broken},
		"no server":          {"--", "true"},
		"an unknown flag":    {"-nope"},
		"a missing server":   {"-server", filepath.Join(t.TempDir(), "missing"), "--", "true"},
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
