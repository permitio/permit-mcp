package main

import (
	"strings"
	"testing"
)

// Events as go test -json writes them, one per line.
const (
	noTests  = `{"Action":"skip","Package":"m/empty"}`
	outA     = `{"Action":"output","Package":"m/a","Test":"TestA","Output":"--- PASS: TestA\n"}`
	passA    = `{"Action":"pass","Package":"m/a","Test":"TestA"}`
	failB    = `{"Action":"fail","Package":"m/a","Test":"TestB"}`
	skipB    = `{"Action":"skip","Package":"m/a","Test":"TestB"}`
	skipBSub = `{"Action":"skip","Package":"m/a","Test":"TestB/sub"}`
	passB    = `{"Action":"pass","Package":"m/a","Test":"TestB"}`
	pkgPass  = `{"Action":"pass","Package":"m/a"}`
	pkgFail  = `{"Action":"fail","Package":"m/b","FailedBuild":"m/b"}`
)

func TestCheck(t *testing.T) {
	longLine := `{"Action":"output","Output":"` + strings.Repeat("x", maxLineBytes) + `"}`
	tests := []struct {
		name       string
		events     []string
		wantExit   int
		wantOutput string
	}{
		{
			name: "all passed", events: []string{noTests, outA, passA, passB, pkgPass},
			wantOutput: "--- PASS: TestA\ncheckgotest: 2 passed, 0 failed, 0 skipped\n",
		},
		{
			name: "a test failed", events: []string{passA, failB},
			wantExit: exitFailed, wantOutput: "tests failed:\n    m/a TestB\n",
		},
		{
			name: "a test skipped", events: []string{passA, skipB, pkgPass},
			wantExit: exitFailed, wantOutput: "which no test may do:\n    m/a TestB\n",
		},
		{
			name: "a subtest skipped", events: []string{passA, skipBSub, passB, pkgPass},
			wantExit: exitFailed, wantOutput: "m/a TestB/sub",
		},
		{
			name: "a package failed to build", events: []string{passA, pkgPass, pkgFail},
			wantExit: exitFailed, wantOutput: "packages failed to build or run:\n    m/b\n",
		},
		{name: "no input", wantExit: exitDidNotRun, wantOutput: "DID NOT RUN: no test ran"},
		{
			name: "only packages without tests", events: []string{noTests, pkgPass},
			wantExit: exitDidNotRun, wantOutput: "DID NOT RUN: no test ran",
		},
		{
			name: "not go test -json output", events: []string{passA, "ok  \tm/a\t0.1s"},
			wantExit: exitDidNotRun, wantOutput: "DID NOT RUN: 1 lines are not go test -json",
		},
		{
			name: "a line that is too long", events: []string{passA, longLine},
			wantExit: exitDidNotRun, wantOutput: "DID NOT RUN: reading the input",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output strings.Builder
			exit := check(strings.NewReader(strings.Join(tt.events, "\n")), &output)
			if exit != tt.wantExit {
				t.Errorf("check() = %d, want %d", exit, tt.wantExit)
			}
			if !strings.Contains(output.String(), tt.wantOutput) {
				t.Errorf("output does not contain %q:\n%.2000s", tt.wantOutput, output.String())
			}
		})
	}
}
