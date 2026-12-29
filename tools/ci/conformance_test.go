package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The stand-ins of TestConformance. Node stands in for the suite. A run is named by its version,
// or by its scenario; it says what the file STUB_<run> beside the stand-in holds and exits with
// STUB_EXIT_<run>. Both default to a run in which only expected checks failed. They are files,
// because the script gives node an environment of its own.
const (
	standInPnpm = `#!/usr/bin/env bash
printf '%s\n' "$*" >>"$CALLS"
[[ -z ${STUB_NO_INSTALL-} ]] || exit 1
dir=$2/node_modules/@modelcontextprotocol/conformance/dist
[[ -n ${STUB_NO_SUITE-} ]] || { mkdir -p "$dir" && : >"$dir/index.js"; }
`
	standInBuild = `#!/usr/bin/env bash
[[ -z ${STUB_NO_BUILD-} ]] || exit 1
while [[ $# -gt 0 ]]; do [[ $1 == -o ]] && out=$2; shift; done
cat >"$out" <<'EOF'
#!/usr/bin/env bash
[[ -z ${STUB_NO_SERVER-} ]] || exit 2
while [[ $1 != -- ]]; do shift; done
shift
exec "$@"
EOF
chmod +x "$out"
`
	standInNode = `#!/usr/bin/env bash
echo "ran: $*"
echo "sees: ${PERMIT_API_KEY-no key}"
says='Total: 3 passed, 1 failed'
while [[ $# -gt 0 ]]; do
  [[ $1 == --requirements ]] && run=${2//-/_}
  [[ $1 == --scenario ]] && run=${2//-/_} says='Passed: 14/14, 0 failed, 0 warnings'
  shift
done
says+='\nBaseline check passed: all failures are expected.'
stubs=$(dirname -- "$0")
[[ ! -f $stubs/STUB_$run ]] || says=$(<"$stubs/STUB_$run")
printf '%b\n' "$says"
[[ ! -f $stubs/STUB_EXIT_$run ]] || exit "$(<"$stubs/STUB_EXIT_$run")"
`
)

func TestConformance(t *testing.T) {
	const (
		unexpected = `Total: 3 passed, 1 failed\n\e[31mUnexpected failures (not in baseline):\e[0m`
		stale      = `Total: 4 passed, 0 failed\n\e[31mStale baseline entries (now passing):\e[0m`
		crashed    = `TypeError: planted`
		nothing    = `Total: 0 passed, 0 failed\nBaseline check passed: all failures are expected.`
		headers    = `Passed: 10/14, 4 failed\nUnexpected failures (not in baseline):`
		noHeaders  = `Passed: 0/0, 0 failed\nBaseline check passed: all failures are expected.`
	)
	tests := []struct {
		name   string
		env    []string
		code   int
		output string
	}{
		{"only expected failures", nil, 0, "== 2026-07-28"},
		{
			"a new failure",
			[]string{"STUB_2025_11_25=" + unexpected, "STUB_EXIT_2025_11_25=1"},
			1, "== 2026-07-28",
		},
		{
			"an expected failure that passes",
			[]string{"STUB_2026_07_28=" + stale, "STUB_EXIT_2026_07_28=1"},
			1, "Stale baseline",
		},
		{
			"a suite that crashes",
			[]string{"STUB_2025_11_25=" + crashed, "STUB_EXIT_2025_11_25=1"},
			2, "planted",
		},
		{"a suite that judges nothing", []string{"STUB_2025_11_25=" + crashed}, 2, "planted"},
		{"a suite that runs no check", []string{"STUB_2026_07_28=" + nothing}, 2, "Total: 0"},
		{
			"a run that did not complete and a finding",
			[]string{
				"STUB_2025_11_25=" + crashed, "STUB_EXIT_2025_11_25=1",
				"STUB_2026_07_28=" + unexpected, "STUB_EXIT_2026_07_28=1",
			},
			2, "Unexpected failures",
		},
		{
			"a failure that the suite does not score",
			[]string{
				"STUB_http_header_validation=" + headers, "STUB_EXIT_http_header_validation=1",
			},
			1, "== http-header-validation",
		},
		{
			"an unscored scenario that runs no check",
			[]string{"STUB_http_header_validation=" + noHeaders},
			2, "Passed: 0/0",
		},
		{"a server that does not start", []string{"STUB_NO_SERVER=1"}, 2, "did not complete"},
		{"packages that are not installed", []string{"STUB_NO_INSTALL=1"}, 2, "did not complete"},
		{"no suite among the packages", []string{"STUB_NO_SUITE=1"}, 2, "did not complete"},
		{"a server that does not build", []string{"STUB_NO_BUILD=1"}, 2, "did not complete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel() // Each run starts many processes and has a folder of its own.
			r := newRepository(t)
			r.write("bin/pnpm", standInPnpm, 0o700)
			r.write("tools/conformance/expected-failures.yml", "server: []\n", 0o600)
			r.write("tools/go.mod", "module tools\n", 0o600)
			stubs := t.TempDir()
			write(t, filepath.Join(stubs, "go"), standInBuild, 0o700)
			write(t, filepath.Join(stubs, "node"), standInNode, 0o700)
			calls := filepath.Join(stubs, "calls")
			for _, setting := range tt.env {
				name, value, _ := strings.Cut(setting, "=")
				write(t, filepath.Join(stubs, name), value, 0o600)
			}
			path := stubs + string(os.PathListSeparator) + os.Getenv("PATH")
			env := append([]string{
				"PATH=" + path, "CALLS=" + calls, "PERMIT_API_KEY=permit_key_FAKE",
			}, tt.env...)
			got := r.script(env, "conformance.sh")
			got.want(t, tt.code, tt.output)
			if tt.code == 0 {
				for _, want := range []string{
					"== 2025-11-25", "server --url {url} --requirements 2025-11-25",
					"--requirements 2026-07-28",
					"--scenario http-header-validation --spec-version 2026-07-28",
					"--expected-failures ", "/tools/conformance/expected-failures.yml",
					"sees: no key",
				} {
					got.want(t, 0, want)
				}
				if installed := read(t, calls); !strings.Contains(installed, "--frozen-lockfile") {
					t.Errorf("the packages were installed with %s", installed)
				}
				if outside := unguarded(got.output); strings.Contains(outside, "ran:") {
					t.Errorf("the output of the suite is not guarded:\n%s", got.output)
				}
			}
		})
	}
}

func TestSurfaceChanges(t *testing.T) {
	const (
		file = "internal/server/testdata/surface.json"
		tool = `{"scope":"permit:read","inputSchema":{"type":"object"}}`
	)
	snapshot := func(name string) string { return `{"tools":{"` + name + `":` + tool + `}}` }
	env := goEnv(t)
	r := newRepository(t)
	r.write("tools/cmd/surfacediff/main.go",
		read(t, filepath.Join(repoRoot(t), "tools", "cmd", "surfacediff", "main.go")), 0o600)
	var versions strings.Builder
	for line := range strings.Lines(read(t, filepath.Join(repoRoot(t), "tools", "go.mod"))) {
		if strings.HasPrefix(line, "go ") || strings.HasPrefix(line, "toolchain ") {
			versions.WriteString(line)
		}
	}
	r.write("tools/go.mod", "module tools\n\n"+versions.String(), 0o600)
	without := r.commit()
	r.write(file, snapshot("whoami"), 0o600)
	with := r.commit()

	summary := filepath.Join(t.TempDir(), "summary")
	inCI := append([]string{"GITHUB_STEP_SUMMARY=" + summary}, env...)

	r.script(inCI, "surface-changes.sh", without).want(t, 0, "there is nothing to compare")
	r.script(inCI, "surface-changes.sh", with).want(t, 0, "Changes of what clients see: none.")

	r.write(file, snapshot("who_am_i"), 0o600)
	got := r.script(inCI, "surface-changes.sh", with)
	got.want(t, 0, "BREAKING      whoami: removed")
	got.want(t, 0, "non-breaking  who_am_i: added")
	if strings.Contains(unguarded(got.output), "BREAKING      whoami") {
		t.Errorf("the changes are not guarded:\n%s", got.output)
	}
	if said := read(t, summary); !strings.Contains(said, "BREAKING      whoami: removed\n") {
		t.Errorf("the job summary says %q", said)
	}
	r.script(env, "surface-changes.sh", with).want(t, 0, "BREAKING      whoami: removed")

	// What the base got since this branch left it is no change of this branch.
	r.git("checkout", "--quiet", "-b", "base", with)
	r.write(file, snapshot("planted"), 0o600)
	r.commit()
	r.git("checkout", "--quiet", "trunk")
	r.script(env, "surface-changes.sh", "base").want(t, 0, "Changes of what clients see: none.")

	r.script(env, "surface-changes.sh", "no-such-commit").want(t, 2, "there is no commit")
	r.script(env, "surface-changes.sh", "--help").want(t, 2, "there is no commit")
	r.script(env, "surface-changes.sh").want(t, 2, "usage")
	r.write(file, "not JSON", 0o600)
	r.script(env, "surface-changes.sh", with).want(t, 2, "Not compared")
}
