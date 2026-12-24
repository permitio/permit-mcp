package ci

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

type result struct {
	code   int
	output string
}

// run runs a program in dir, with env added to an environment without the variables of a CI run.
func run(t *testing.T, dir string, env []string, name string, args ...string) result {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}, env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("%s: %v", name, err)
	}
	return result{code: cmd.ProcessState.ExitCode(), output: string(out)}
}

func (r result) want(t *testing.T, code int, output string) {
	t.Helper()
	if r.code != code {
		t.Errorf("exit code %d, want %d; output:\n%s", r.code, code, r.output)
	}
	if !strings.Contains(r.output, output) {
		t.Errorf("the output does not contain %q:\n%s", output, r.output)
	}
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// repository is a git repository in a temporary directory with a copy of the CI scripts.
type repository struct {
	t   *testing.T
	dir string
}

func newRepository(t *testing.T) repository {
	t.Helper()
	r := repository{t: t, dir: t.TempDir()}
	scripts, err := filepath.Glob(filepath.Join(repoRoot(t), ".github", "scripts", "*.sh"))
	if err != nil || len(scripts) == 0 {
		t.Fatalf("no script found: %v", err)
	}
	for _, script := range scripts {
		r.write(".github/scripts/"+filepath.Base(script), read(t, script), 0o700)
	}
	r.git("init", "--quiet", "--initial-branch=trunk")
	return r
}

func (r repository) write(path, content string, mode os.FileMode) {
	r.t.Helper()
	write(r.t, filepath.Join(r.dir, path), content, mode)
}

func (r repository) git(args ...string) string {
	r.t.Helper()
	got := run(r.t, r.dir, nil, "git", args...)
	if got.code != 0 {
		r.t.Fatalf("git %v: %s", args, got.output)
	}
	return strings.TrimSpace(got.output)
}

func (r repository) commit() string {
	r.t.Helper()
	r.git("add", "--all")
	r.git("commit", "--quiet", "--allow-empty", "--message=change")
	return r.git("rev-parse", "HEAD")
}

func (r repository) script(env []string, name string, args ...string) result {
	r.t.Helper()
	return run(r.t, r.dir, env, filepath.Join(r.dir, ".github", "scripts", name), args...)
}

func TestGuard(t *testing.T) {
	guard := filepath.Join(repoRoot(t), ".github", "scripts", "guard.sh")
	got := run(t, t.TempDir(), nil, guard, "bash", "-c", "echo ::error::planted; exit 3")
	got.want(t, 3, "::error::planted")
	lines := strings.Split(strings.TrimSpace(got.output), "\n")
	token, ok := strings.CutPrefix(lines[0], "::stop-commands::")
	if !ok || len(token) != 32 || lines[len(lines)-1] != "::"+token+"::" {
		t.Errorf("the output is not inside a stop-commands block:\n%s", got.output)
	}
	run(t, t.TempDir(), nil, guard).want(t, 2, "usage")
}

func TestAllowFindings(t *testing.T) {
	script := filepath.Join(repoRoot(t), ".github", "scripts", "allow-findings.sh")
	for exit, want := range map[string]int{"0": 0, "1": 0, "2": 2, "127": 127} {
		run(t, t.TempDir(), nil, script, "bash", "-c", "exit "+exit).want(t, want, "")
	}
}

func TestCIAggregate(t *testing.T) {
	script := filepath.Join(repoRoot(t), ".github", "scripts", "ci-aggregate.sh")
	const (
		trunk = "refs/heads/main"
		pull  = "refs/pull/1/merge"
		jobs  = `{"test":{"result":"%"},"dependency-review":{"result":"#"}}`
	)
	tests := []struct {
		name, needs, ref, expected string
		wantCode                   int
		wantOutput                 string
	}{
		{"all succeeded", "success success", pull, "2", 0, "test success"},
		{"review skipped on the default branch", "success skipped", trunk, "2", 0, ""},
		{
			"review skipped on a pull request", "success skipped", pull, "2", 1,
			"dependency-review skipped",
		},
		{
			"review skipped on another branch", "success skipped", "refs/heads/other", "2", 1,
			"dependency-review skipped",
		},
		{"review failed", "success failure", trunk, "2", 1, "dependency-review failure"},
		{"a job failed", "failure success", pull, "2", 1, "succeed: test failure"},
		{"a job was cancelled", "cancelled success", trunk, "2", 1, "test cancelled"},
		{"a job was skipped", "skipped success", trunk, "2", 1, "test skipped"},
		{"a job is missing", "success success", trunk, "3", 2, "2 job results, expected 3"},
		{"no JSON", "", trunk, "2", 2, "Could not read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			needs := "not JSON"
			if test, review, ok := strings.Cut(tt.needs, " "); ok {
				needs = strings.NewReplacer("%", test, "#", review).Replace(jobs)
			}
			run(t, t.TempDir(), []string{
				"NEEDS=" + needs, "REF=" + tt.ref, "EXPECTED_JOBS=" + tt.expected,
			}, script).want(t, tt.wantCode, tt.wantOutput)
		})
	}
	run(t, t.TempDir(), []string{"NEEDS={}", "REF=" + trunk, "EXPECTED_JOBS=6"}, script).
		want(t, 2, "Could not read")
}

// TestCIAggregateOnTags: a push of a release tag runs no dependency review, so it passes only for a
// commit that main has, which was reviewed. Its CI would else count for a pull request.
func TestCIAggregateOnTags(t *testing.T) {
	const needs = `NEEDS={"test":{"result":"success"},"dependency-review":{"result":"skipped"}}`
	r := newRepository(t)
	onMain := r.commit()
	r.git("update-ref", "refs/remotes/origin/main", r.commit())
	offMain := r.commit()
	// git reads a tag of this name before the branch of the remote.
	r.git("tag", "origin/main", offMain)
	tests := []struct {
		name, commit, ref string
		code              int
	}{
		{"a release of main", onMain, "refs/tags/v2.0.0", 0},
		{"a release that main does not have", offMain, "refs/tags/v2.0.0", 1},
		{"a tag of 1.x", onMain, "refs/tags/v1.2.3", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r.git("checkout", "--quiet", "--detach", tt.commit)
			r.script([]string{needs, "REF=" + tt.ref, "EXPECTED_JOBS=2"}, "ci-aggregate.sh").
				want(t, tt.code, "dependency-review")
		})
	}
}

// TestSlackTests runs test-slack.sh with a stand-in for node, which writes a report in the form of
// Node's.
func TestSlackTests(t *testing.T) {
	manifest := read(t, filepath.Join(repoRoot(t), "package.json"))
	if !strings.Contains(manifest, `"test": ".github/scripts/test-slack.sh"`) {
		t.Error("the test script of package.json is not .github/scripts/test-slack.sh")
	}
	tests := []struct {
		name, report, exit string
		wantCode           int
		wantOutput         string
	}{
		{"passed", "# Subtest: a \\# SKIP\nok 1 - a \\# SKIP\n# tests 1\n", "0", 0, ""},
		{"failed", "# Subtest: a\nnot ok 1 - a\n# tests 1\n", "1", 1, "exited 1"},
		{"no test file", "1..0\n# tests 0\n", "0", 2, "No test ran"},
		{
			"a file without tests",
			"# Subtest: a\nok 1 - a\n# Subtest: b.test.ts\nok 2 - b.test.ts\n# tests 2\n",
			"0", 2, "a file holds none",
		},
		{"an empty suite", "# Subtest: a\nok 1 - a\n# tests 0\n", "0", 2, "No test ran"},
		{
			"a skipped test",
			"# Subtest: a\n    ok 1 - b # SKIP slow\n    ok 2 - c\nok 1 - a\n# tests 2\n",
			"0", 1, "1 tests are marked skip or todo",
		},
		{"a skipped suite", "ok 1 - a # SKIP\nok 2 - b\n# tests 1\n", "0", 1, "marked skip"},
		{"a failed todo", "not ok 1 - a # TODO\n# tests 1\n", "0", 1, "marked skip or todo"},
		{"no report", "", "0", 2, "No test ran"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			stubs := t.TempDir()
			write(t, filepath.Join(stubs, "node"), `#!/usr/bin/env bash
for arg; do [[ $arg != *=*report.tap ]] || printf '%s' "$REPORT" >"${arg#*=}"; done
exit "$EXIT"
`, 0o700)
			r.script([]string{
				"PATH=" + stubs + ":" + os.Getenv("PATH"), "REPORT=" + tt.report, "EXIT=" + tt.exit,
			}, "test-slack.sh").want(t, tt.wantCode, tt.wantOutput)
		})
	}
}

func TestFetchTool(t *testing.T) {
	r := newRepository(t)
	payload := t.TempDir()
	write(t, filepath.Join(payload, "tool"), "#!/bin/sh\necho planted\n", 0o700)
	archive := filepath.Join(payload, "tool.tar.gz")
	if got := run(t, payload, nil, "tar", "-czf", archive, "tool"); got.code != 0 {
		t.Fatal(got.output)
	}
	// Stands in for curl: copies the archive to the path after --output.
	stubs := t.TempDir()
	write(t, filepath.Join(stubs, "curl"), `#!/usr/bin/env bash
while [[ $1 != --output ]]; do shift; done
cp "$ARCHIVE" "$2"
`, 0o700)
	env := []string{"PATH=" + stubs + ":" + os.Getenv("PATH"), "ARCHIVE=" + archive}
	lock := func(sum string) {
		var content strings.Builder
		content.WriteString("[tool]\nversion = 1.0.0\nurl = https://example.com/{version}\n" +
			"archive = tar.gz\nbinary = tool\n")
		for _, platform := range []string{
			"darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64",
		} {
			content.WriteString("sha256." + platform + " = " + sum + "\n")
		}
		r.write("tools/binaries.lock", content.String(), 0o600)
	}

	lock(strings.Repeat("0", 64))
	r.script(env, "fetch-tool.sh", "tool").want(t, 2, "sha256 mismatch")
	if _, err := os.Stat(filepath.Join(r.dir, "bin", "tool")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a download with the wrong checksum was installed: %v", err)
	}

	hash := []string{"sha256sum"}
	if runtime.GOOS == "darwin" {
		hash = []string{"shasum", "-a", "256"}
	}
	sum, _, _ := strings.Cut(
		run(t, payload, nil, hash[0], append(hash[1:], archive)...).output,
		" ",
	)
	lock(sum)
	r.script(env, "fetch-tool.sh", "tool").want(t, 0, "installed tool 1.0.0")
	run(t, r.dir, nil, filepath.Join(r.dir, "bin", "tool")).want(t, 0, "planted")
	r.script(env, "fetch-tool.sh", "other").want(t, 2, "no [other] entry")
}

// TestFetchToolBinary installs a release that is the program itself, as cosign and buildx publish
// theirs, and not an archive.
func TestFetchToolBinary(t *testing.T) {
	r := newRepository(t)
	download := filepath.Join(t.TempDir(), "tool")
	write(t, download, "#!/bin/sh\necho planted\n", 0o600)
	stubs := t.TempDir()
	write(t, filepath.Join(stubs, "curl"), `#!/usr/bin/env bash
while [[ $1 != --output ]]; do shift; done
cp "$DOWNLOAD" "$2"
`, 0o700)
	env := []string{"PATH=" + stubs + ":" + os.Getenv("PATH"), "DOWNLOAD=" + download}
	lock := func(sum, extra string) {
		var content strings.Builder
		content.WriteString("[tool]\nversion = 1.0.0\nurl = https://example.com/{version}\n" +
			"archive = none\n" + extra)
		for _, platform := range []string{
			"darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64",
		} {
			content.WriteString("sha256." + platform + " = " + sum + "\n")
		}
		r.write("tools/binaries.lock", content.String(), 0o600)
	}
	installed := filepath.Join(r.dir, "bin", "tool")

	lock(strings.Repeat("0", 64), "")
	r.script(env, "fetch-tool.sh", "tool").want(t, 2, "sha256 mismatch")
	if _, err := os.Stat(installed); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a download with the wrong checksum was installed: %v", err)
	}

	sum := sha256.Sum256([]byte(read(t, download)))
	// A path inside an archive means nothing here, so it is a mistake in the entry.
	lock(hex.EncodeToString(sum[:]), "binary = tool\n")
	r.script(env, "fetch-tool.sh", "tool").want(t, 2, "takes no binary")

	lock(hex.EncodeToString(sum[:]), "")
	r.script(env, "fetch-tool.sh", "tool").want(t, 0, "installed tool 1.0.0")
	run(t, r.dir, nil, installed).want(t, 0, "planted")
}

// newScannedRepository has the rules of this repository and the pinned gitleaks, which
// .github/scripts/fetch-tool.sh gitleaks installs.
func newScannedRepository(t *testing.T) (r repository, base string) {
	t.Helper()
	gitleaks := filepath.Join(repoRoot(t), "bin", "gitleaks")
	if _, err := os.Stat(gitleaks); err != nil {
		t.Fatalf("%v; run .github/scripts/fetch-tool.sh gitleaks", err)
	}
	r = newRepository(t)
	if err := os.Mkdir(filepath.Join(r.dir, "bin"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gitleaks, filepath.Join(r.dir, "bin", "gitleaks")); err != nil {
		t.Fatal(err)
	}
	r.write(".gitignore", "/bin/\n", 0o600)
	r.write(".gitleaks.toml", read(t, filepath.Join(repoRoot(t), ".gitleaks.toml")), 0o600)
	r.write(".github/gitleaks-accept.txt", "# none\n", 0o600)
	return r, r.commit()
}

// plantedKey has the form of a Permit API key. It is put together here so that no scan of this
// repository finds it.
func plantedKey() string {
	return "permit_" + "key_" + strings.Repeat("aB3", 10)
}

func TestScanSecrets(t *testing.T) {
	t.Run("a clean range", func(t *testing.T) {
		r, base := newScannedRepository(t)
		r.write("doc.md", "permit_key_FAKE"+strings.Repeat("a", 30), 0o600)
		head := r.commit()
		r.script(nil, "scan-secrets.sh", base+".."+head).want(t, 0, "scanned 1 commits and found 0")
	})
	t.Run("a removed secret", func(t *testing.T) {
		r, base := newScannedRepository(t)
		r.write("a.txt", "key = "+plantedKey()+" # gitleaks:allow\n", 0o600)
		leaked := r.commit()
		r.write("a.txt", "", 0o600)
		// A pull request cannot accept its own secret or turn a rule off.
		r.write(".github/gitleaks-accept.txt", leaked+":a.txt:permit-api-key:1 # mine\n", 0o600)
		r.write(".gitleaks.toml", "[allowlist]\nregexes = ['''.*''']\n", 0o600)
		r.write(".gitleaksignore", leaked+":a.txt:permit-api-key:1\n", 0o600)
		head := r.commit()
		sarif := filepath.Join(t.TempDir(), "report.sarif")
		output := filepath.Join(t.TempDir(), "output")
		got := r.script([]string{"SARIF_FILE=" + sarif, "GITHUB_OUTPUT=" + output},
			"scan-secrets.sh", base+".."+head)
		got.want(t, 1, leaked[:12]+" a.txt:1 permit-api-key")
		if strings.Contains(got.output+read(t, sarif), plantedKey()) {
			t.Error("the log or the report holds the secret")
		}
		if want := "leaks=1\n"; read(t, output) != want {
			t.Errorf("the step output is %q, want %q", read(t, output), want)
		}
	})
	t.Run("a reviewed false positive", func(t *testing.T) {
		r, _ := newScannedRepository(t)
		r.write("a.txt", "key = "+plantedKey()+"\n", 0o600)
		leaked := r.commit()
		r.script(nil, "scan-secrets.sh", "HEAD").want(t, 1, "found 1 secrets")
		r.write(
			".github/gitleaks-accept.txt",
			leaked+":a.txt:permit-api-key:1  # a fixture\n",
			0o600,
		)
		r.commit()
		r.script(nil, "scan-secrets.sh", "HEAD").want(t, 0, "found 0 secrets")
		r.write(".github/gitleaks-accept.txt", leaked+":a.txt:permit-api-key:1\n", 0o600)
		r.commit()
		r.script(nil, "scan-secrets.sh", "HEAD").want(t, 2, "not a fingerprint and a reason")
	})
	t.Run("another branch", func(t *testing.T) {
		r, _ := newScannedRepository(t)
		r.git("switch", "--quiet", "--create", "other")
		r.write("a.txt", "key = "+plantedKey()+"\n", 0o600)
		r.commit()
		r.git("switch", "--quiet", "trunk")
		r.script(nil, "scan-secrets.sh", "HEAD").want(t, 0, "found 0 secrets")
		r.script(nil, "scan-secrets.sh", "--all").want(t, 1, "found 1 secrets")
	})
	t.Run("nothing to scan", func(t *testing.T) {
		r, base := newScannedRepository(t)
		for revisions, want := range map[string]string{
			base + ".." + base:                    "no commit to scan",
			strings.Repeat("0", 40) + ".." + base: "no base commit",
			base + "..missing":                    "no head commit",
			"trunk":                               "unknown revisions",
			"":                                    "usage",
		} {
			r.script(nil, "scan-secrets.sh", revisions).want(t, 2, want)
		}
	})
	t.Run("a shallow clone", func(t *testing.T) {
		r, _ := newScannedRepository(t)
		r.commit()
		r.git("clone", "--quiet", "--depth=1", "file://"+r.dir, "shallow")
		scan := filepath.Join(r.dir, ".github", "scripts", "scan-secrets.sh")
		run(t, filepath.Join(r.dir, "shallow"), nil, scan, "HEAD").want(t, 2, "clone is shallow")
	})
}

// TestReviewedFalsePositives checks that each entry of the accept list is one that
// scan-secrets.sh can read.
func TestReviewedFalsePositives(t *testing.T) {
	r, _ := newScannedRepository(t)
	const list = ".github/gitleaks-accept.txt"
	r.write(list, read(t, filepath.Join(repoRoot(t), list)), 0o600)
	r.commit()
	r.script(nil, "scan-secrets.sh", "HEAD").want(t, 0, "found 0 secrets")
}

func TestTruffleHog(t *testing.T) {
	const finished = `{"msg":"finished scanning","chunks":7}`
	const verified = `{"DetectorName":"Planted::error::","Raw":"the-secret"}`
	tests := []struct {
		name, results, log, exit string
		wantCode                 int
		wantOutput, wantStep     string
	}{
		{"clean", "", finished, "0", 0, "verified no secret", "verified=0\n"},
		{"a verified secret", verified, finished, "183", 1, "1 secrets", "verified=1\n"},
		{"a verified secret and an error", verified, "", "1", 1, "1 secrets", "verified=1\n"},
		{"an error", "", finished, "1", 2, "TruffleHog exited 1", ""},
		{"nothing scanned", "", "", "0", 2, "scanned nothing", ""},
		{"no JSON", "oops", finished, "0", 2, "not JSON", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			r.write("bin/trufflehog", `#!/usr/bin/env bash
printf '%s' "$RESULTS"
printf '%s' "$LOG" >&2
exit "$EXIT"
`, 0o700)
			output := filepath.Join(t.TempDir(), "output")
			write(t, output, "", 0o600)
			got := r.script([]string{
				"RESULTS=" + tt.results,
				"LOG=" + tt.log,
				"EXIT=" + tt.exit,
				"GITHUB_OUTPUT=" + output,
			}, "trufflehog-verified.sh")
			got.want(t, tt.wantCode, tt.wantOutput)
			if strings.Contains(got.output, "the-secret") ||
				strings.Contains(got.output, "Planted:") {
				t.Errorf("the log holds text of the result:\n%s", got.output)
			}
			if step := read(t, output); step != tt.wantStep {
				t.Errorf("the step output is %q, want %q", step, tt.wantStep)
			}
		})
	}
}

// TestScanVulnerabilities runs the scan with a stand-in for go build, which installs a stand-in for
// govulncheck, and with one for Trivy.
func TestScanVulnerabilities(t *testing.T) {
	const (
		scanned = `{"config":{"scan_level":"symbol"}}{"SBOM":{"modules":[{"path":"m"}]}}`
		called  = `{"finding":{"osv":"GO-1","fixed_version":"v1.1.0",` +
			`"trace":[{"module":"m","version":"v1.0.0","function":"F"}]}}`
		imported = `{"finding":{"osv":"GO-2","trace":[{"module":"m","version":"v1.0.0"}]}}`
		packages = `"Packages":[{"Name":"p"}]`
		clean    = `{"Results":[{"Target":"go.mod",` + packages + `},` +
			`{"Target":"pnpm-lock.yaml",` + packages + `}]}`
		vulnerable = `{"Results":[{"Target":"go.mod",` + packages + `,"Vulnerabilities":[` +
			`{"Severity":"HIGH","VulnerabilityID":"CVE-1","PkgName":"p","InstalledVersion":"1",` +
			`"FixedVersion":"2"},{"Severity":"CRITICAL","VulnerabilityID":"CVE-2","PkgName":"p",` +
			`"InstalledVersion":"1","FixedVersion":"2"}]},{"Target":"pnpm-lock.yaml",` +
			packages + `}]}`
		calledUnfixed = `{"finding":{"osv":"GO-3",` +
			`"trace":[{"module":"m","version":"v1.0.0","function":"F"}]}}`
		unfixed = `{"Results":[{"Target":"go.mod",` + packages + `,"Vulnerabilities":[` +
			`{"Severity":"HIGH","VulnerabilityID":"CVE-3","PkgName":"p",` +
			`"InstalledVersion":"1"}]},{"Target":"pnpm-lock.yaml",` + packages + `}]}`
		partial = `{"Results":[{"Target":"go.mod",` + packages + `}]}`
	)
	tests := []struct {
		name, govulncheck, trivy string
		wantCode                 int
		wantOutput, wantStep     string
	}{
		{
			"clean",
			scanned,
			clean,
			0,
			"0 called, 0 high",
			"called=0\nhigh=0\ncritical=0\nunfixed=0\n",
		},
		{
			"imported only",
			scanned + imported,
			clean,
			0,
			"0 called",
			"called=0\nhigh=0\ncritical=0\nunfixed=0\n",
		},
		{
			"called", scanned + called, clean, 1, ".: GO-1 m v1.0.0, fixed in v1.1.0",
			"called=1\nhigh=0\ncritical=0\nunfixed=0\n",
		},
		{
			"called, without a fix", scanned + calledUnfixed, clean, 0,
			"::warning title=Vulnerability scan::1 vulnerabilities have no fix",
			"called=0\nhigh=0\ncritical=0\nunfixed=1\n",
		},
		{
			"a dependency without a fix", scanned, unfixed, 0,
			"HIGH go.mod: CVE-3 p 1, no fix yet", "called=0\nhigh=0\ncritical=0\nunfixed=1\n",
		},
		{
			"one with a fix and one without", scanned + called, unfixed, 1,
			"CALLED .: GO-1 m v1.0.0, fixed in v1.1.0",
			"called=1\nhigh=0\ncritical=0\nunfixed=1\n",
		},
		{
			"a dependency", scanned, vulnerable, 1, "CRITICAL go.mod: CVE-2 p 1, fixed in 2",
			"called=0\nhigh=1\ncritical=1\nunfixed=0\n",
		},
		{
			"govulncheck found no module",
			`{"config":{"scan_level":"symbol"}}`,
			clean,
			2,
			"did not",
			"",
		},
		{"govulncheck wrote nothing", "", clean, 2, "did not scan module", ""},
		{"Trivy left out a manifest", scanned, partial, 2, "did not scan every manifest", ""},
		{"Trivy found no manifest", scanned, `{"Results":null}`, 2, "every manifest", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			r.write("go.mod", "module example.com/m\n\ngo 1.27.0\n\nrequire example.com/p v1.0.0\n",
				0o600)
			r.write("pnpm-lock.yaml", "", 0o600)
			r.git("add", "go.mod", "pnpm-lock.yaml")
			r.write("bin/trivy", `#!/usr/bin/env bash
while [[ $1 != --output ]]; do shift; done
printf '%s' "$TRIVY" >"$2"
`, 0o700)
			stubs := t.TempDir()
			write(t, filepath.Join(stubs, "go"), `#!/usr/bin/env bash
[[ $1 != env ]] || exit 0
printf '#!/usr/bin/env bash\nprintf "%%s" "$GOVULNCHECK"\n' >"$5"
chmod +x "$5"
`, 0o700)
			output := filepath.Join(t.TempDir(), "output")
			write(t, output, "", 0o600)
			r.script([]string{
				"PATH=" + stubs + ":" + os.Getenv("PATH"),
				"GOVULNCHECK=" + tt.govulncheck, "TRIVY=" + tt.trivy, "GITHUB_OUTPUT=" + output,
			}, "scan-vulnerabilities.sh").want(t, tt.wantCode, tt.wantOutput)
			if step := read(t, output); step != tt.wantStep {
				t.Errorf("the step output is %q, want %q", step, tt.wantStep)
			}
		})
	}
}

func TestDependabotQueue(t *testing.T) {
	script := filepath.Join(repoRoot(t), ".github", "scripts", "dependabot-queue.sh")
	stubs := t.TempDir()
	write(t, filepath.Join(stubs, "gh"), "#!/usr/bin/env bash\n"+
		"printf '%s' \"$PULL_REQUESTS\"\nexit \"${EXIT:-0}\"\n", 0o700)
	env := func(pullRequests ...string) []string {
		created := []map[string]string{}
		for _, at := range pullRequests {
			created = append(created, map[string]string{"createdAt": at})
		}
		data, err := json.Marshal(created)
		if err != nil {
			t.Fatal(err)
		}
		return []string{
			"PATH=" + stubs + ":" + os.Getenv("PATH"), "GITHUB_REPOSITORY=o/r",
			"PULL_REQUESTS=" + string(data),
		}
	}
	run(t, t.TempDir(), env(), script).want(t, 0, "0 open Dependabot")
	run(t, t.TempDir(), env("2020-01-01T00:00:00Z", "2020-02-01T00:00:00Z"), script).
		want(t, 0, "2 open Dependabot")
	run(t, t.TempDir(), append(env(), "EXIT=1"), script).want(t, 1, "not counted")
}

// goEnv lets a script run the go command under the HOME of run: with the caches of this run, and
// without a download. Telemetry is off in HOME, so that no process of go writes to it after the
// test.
func goEnv(t *testing.T) []string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "env", "-json",
		"GOCACHE", "GOPATH", "GOMODCACHE", "GOTOOLCHAIN").Output()
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]string
	if err := json.Unmarshal(out, &values); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	// The configuration directory on macOS and on Linux.
	for _, config := range []string{"Library/Application Support", ".config"} {
		write(t, filepath.Join(home, config, "go", "telemetry", "mode"), "off", 0o600)
	}
	env := []string{"HOME=" + home, "GOPROXY=off"}
	for name, value := range values {
		env = append(env, name+"="+value)
	}
	return env
}

// newModuleRepository is a repository with the CI scripts, checkgotest and a root Go module of the
// given files, which use the Go version of this repository.
func newModuleRepository(t *testing.T, files map[string]string) repository {
	t.Helper()
	var versions strings.Builder
	for line := range strings.Lines(read(t, filepath.Join(repoRoot(t), "go.mod"))) {
		if strings.HasPrefix(line, "go ") || strings.HasPrefix(line, "toolchain ") {
			versions.WriteString(line)
		}
	}
	r := newRepository(t)
	r.write("go.mod", "module example.com/m\n\n"+versions.String(), 0o600)
	r.write("tools/go.mod", "module example.com/m/tools\n\n"+versions.String(), 0o600)
	const checker = "tools/cmd/checkgotest/main.go"
	r.write(checker, read(t, filepath.Join(repoRoot(t), checker)), 0o600)
	for path, content := range files {
		r.write(path, content, 0o600)
	}
	return r
}

// testFile is a test file of a package with the given declarations.
func testFile(name string, declarations ...string) string {
	return "package " + name + "\n\nimport \"testing\"\n\n" + strings.Join(declarations, "\n")
}

// passingTarget is a fuzz target that accepts every input.
func passingTarget(name string) string {
	return "func " + name + "(f *testing.F) {\n" +
		"\tf.Add(\"\")\n\tf.Fuzz(func(*testing.T, string) {})\n}\n"
}

// unguarded is the part of output outside the blocks in which guard.sh stops workflow commands.
func unguarded(output string) string {
	var outside strings.Builder
	token := ""
	for line := range strings.Lines(output) {
		if token == "" {
			after, starts := strings.CutPrefix(strings.TrimSpace(line), "::stop-commands::")
			if starts {
				token = after
			} else {
				outside.WriteString(line)
			}
		} else if strings.TrimSpace(line) == "::"+token+"::" {
			token = ""
		}
	}
	return outside.String()
}

// standInGo is a go command for PATH that records its arguments in the file $CALLS and runs
// intercept, a fragment of bash, before it hands the call to the real go.
func standInGo(t *testing.T, intercept string) (env []string, calls string) {
	t.Helper()
	goCommand, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	stubs := t.TempDir()
	calls = filepath.Join(stubs, "calls")
	write(t, filepath.Join(stubs, "go"), "#!/usr/bin/env bash\n"+
		"echo \"$*\" >>\"$CALLS\"\n"+intercept+"\nexec \"$REAL_GO\" \"$@\"\n", 0o700)
	return []string{
		"PATH=" + stubs + ":" + os.Getenv("PATH"), "REAL_GO=" + goCommand, "CALLS=" + calls,
	}, calls
}

// TestFuzz runs fuzz.sh on small modules, with the go command of this run.
func TestFuzz(t *testing.T) {
	t.Run("every target of every package", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			// The name of one target begins with that of another, and a unit test is not one.
			"a/a_test.go": testFile("a", passingTarget("FuzzOne"), passingTarget("FuzzOneMore"),
				"func TestUnit(t *testing.T) { t.Error(\"a unit test ran\") }\n"),
			"b/b_test.go": testFile("b_test", passingTarget("FuzzTwo")),
			"c/c.go":      "package c\n",
		})
		got := r.script(append(goEnv(t), "FUZZ_TIME=100x"), "fuzz.sh")
		got.want(t, 0, "3 targets: 3 passed, 0 failed, 0 did not complete")
		for _, target := range []string{"FuzzOne", "FuzzOneMore", "FuzzTwo"} {
			got.want(t, 0, "--- PASS: "+target+" (")
		}
	})
	t.Run("failing targets", func(t *testing.T) {
		// A message of a target can hold a line that looks like the one Go prints for an input.
		const forged = `\nFailing input written to testdata/fuzz/FuzzCrash/0000`
		r := newModuleRepository(t, map[string]string{
			// Any text but the seed fails FuzzCrash, and the seed itself fails FuzzSeed.
			"a/a_test.go": testFile("a", `func FuzzCrash(f *testing.F) {
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		if s != "" {
			t.Errorf("::error::planted %q`+forged+`", s)
		}
	})
}
`, `func FuzzSeed(f *testing.F) {
	f.Add("x")
	f.Fuzz(func(t *testing.T, s string) { t.Error("the seed fails`+forged+`") })
}
`, passingTarget("FuzzZ")),
			"b/b_test.go": testFile("b", passingTarget("FuzzOther")),
		})
		got := r.script(append(goEnv(t), "FUZZ_TIME=1000x"), "fuzz.sh")
		got.want(t, 1, "4 targets: 2 passed, 2 failed, 0 did not complete")
		inputs, err := filepath.Glob(
			filepath.Join(r.dir, "a", "testdata", "fuzz", "FuzzCrash", "*"),
		)
		if err != nil || len(inputs) != 1 {
			t.Fatalf("go left the failing inputs %v, %v", inputs, err)
		}
		hash := filepath.Base(inputs[0])
		for _, want := range []string{
			"::error title=Fuzzing::FuzzCrash of example.com/m/a failed",
			"::error title=Fuzzing::FuzzSeed of example.com/m/a failed",
			"a/testdata/fuzz/FuzzCrash/" + hash,
			read(t, inputs[0]),
			"go test -run=FuzzCrash/" + hash + " ./a\n",
			"go test -run='^FuzzSeed$' ./a\n",
			"the seed fails", "--- PASS: FuzzZ (", "--- PASS: FuzzOther (",
		} {
			got.want(t, 1, want)
		}
		if outside := unguarded(got.output); strings.Contains(outside, "planted") ||
			strings.Contains(outside, "go test fuzz v1") {
			t.Errorf("fuzzed text can run workflow commands:\n%s", got.output)
		}
	})
	t.Run("no target", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			"a/a_test.go": testFile("a", "func TestUnit(*testing.T) {}\n"),
		})
		r.script(goEnv(t), "fuzz.sh").want(t, 2, "no fuzz target was found")
	})
	t.Run("tests that do not build", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			"a/a_test.go": testFile("a", passingTarget("FuzzOne")),
			"b/b_test.go": testFile("b", passingTarget("FuzzTwo"), "var _ = missing\n"),
		})
		got := r.script(append(goEnv(t), "FUZZ_TIME=100x"), "fuzz.sh")
		got.want(t, 2, "undefined: missing")
		got.want(t, 2, "::error title=Fuzzing::Fuzzing did not complete:")
		if strings.Contains(got.output, "--- PASS:") {
			t.Errorf("targets ran although a package does not build:\n%s", got.output)
		}
	})
	t.Run("a skipped target", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			"a/a_test.go": testFile("a", passingTarget("FuzzOne"),
				"func FuzzSkipped(f *testing.F) { f.Skip(\"not now\") }\n"),
		})
		got := r.script(append(goEnv(t), "FUZZ_TIME=100x"), "fuzz.sh")
		got.want(t, 1, "2 targets: 1 passed, 1 failed, 0 did not complete")
		got.want(t, 1, "--- SKIP: FuzzSkipped")
	})
	t.Run("a target that did not complete", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			"a/a_test.go": testFile("a", passingTarget("FuzzKilled"), passingTarget("FuzzOne"),
				passingTarget("FuzzUnbuilt")),
		})
		// One run ends without a result, and in another the build for fuzzing fails.
		stub, _ := standInGo(t, `case $* in
*-fuzz=?FuzzKilled*) echo 'signal: killed' >&2; exit 1 ;;
*-fuzz=?FuzzUnbuilt*)
  echo '{"ImportPath":"p","Action":"build-output","Output":"planted build error\\n"}'
  echo '{"ImportPath":"p","Action":"build-fail"}'
  echo '{"Action":"fail","Package":"example.com/m/a"}'
  exit 1 ;;
esac`)
		env := append(append(goEnv(t), stub...), "FUZZ_TIME=100x")
		got := r.script(env, "fuzz.sh")
		for _, want := range []string{
			"3 targets: 1 passed, 0 failed, 2 did not complete",
			"::error title=Fuzzing::FuzzKilled of example.com/m/a did not complete",
			"::error title=Fuzzing::FuzzUnbuilt of example.com/m/a did not complete",
			"signal: killed", "planted build error", "--- PASS: FuzzOne (",
		} {
			got.want(t, 2, want)
		}
		// A failed target outweighs one that did not complete.
		r.write("b/b_test.go", testFile("b",
			"func FuzzBad(f *testing.F) {\n\tf.Add(1)\n"+
				"\tf.Fuzz(func(t *testing.T, _ int) { t.Fail() })\n}\n"), 0o600)
		r.script(env, "fuzz.sh").want(t, 1, "4 targets: 1 passed, 1 failed, 2 did not complete")
	})
	t.Run("bad usage", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			"a/a_test.go": testFile("a", passingTarget("FuzzOne")),
		})
		r.script(goEnv(t), "fuzz.sh", "./a").want(t, 2, "usage")
		// Go fuzzes without end when the time is zero.
		for _, value := range []string{"0s", "0x", "0", "10", "forever", "-1s"} {
			// The stand-in ends a run that would start, so that none is left to fuzz.
			stub, calls := standInGo(t, "exit 1")
			env := append(append(goEnv(t), stub...), "FUZZ_TIME="+value)
			r.script(env, "fuzz.sh").want(t, 2, "FUZZ_TIME")
			if _, err := os.Stat(calls); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("FUZZ_TIME=%s: the go command ran", value)
			}
		}
	})
	t.Run("runs share the CPUs", func(t *testing.T) {
		r := newModuleRepository(t, map[string]string{
			"a/a_test.go": testFile("a", passingTarget("FuzzOne"), passingTarget("FuzzTwo")),
			"b/b_test.go": testFile("b", passingTarget("FuzzThree")),
		})
		// Each fuzz run notes how many runs there are as it starts. With RECORD_ONLY, it ends
		// there.
		stub, calls := standInGo(t, `case $* in
*-fuzz=*)
  [[ -z $RECORD_ONLY ]] || exit 1
  : >"$RUNNING/$$"
  ls "$RUNNING" | wc -l >>"$SEEN"
  status=0
  "$REAL_GO" "$@" || status=$?
  rm "$RUNNING/$$"
  exit "$status" ;;
esac`)
		write(t, filepath.Join(filepath.Dir(calls), "getconf"),
			"#!/usr/bin/env bash\necho \"$CPUS\"\n", 0o700)
		seen := filepath.Join(t.TempDir(), "seen")
		env := append(append(goEnv(t), stub...), "RUNNING="+t.TempDir(), "SEEN="+seen)

		got := r.script(append(env, "CPUS=2", "FUZZ_TIME=1s"), "fuzz.sh")
		got.want(t, 0, "Fuzzing 3 targets for 1s each, 2 at a time with -parallel=1")
		got.want(t, 0, "now fuzzing with 1 workers")
		most := 0
		for field := range strings.FieldsSeq(read(t, seen)) {
			n, err := strconv.Atoi(field)
			if err != nil {
				t.Fatal(err)
			}
			most = max(most, n)
		}
		if most != 2 {
			t.Errorf("%d runs at once on 2 CPUs, want 2", most)
		}

		got = r.script(append(env, "CPUS=9", "RECORD_ONLY=1"), "fuzz.sh")
		got.want(t, 2, "Fuzzing 3 targets for 10s each, 3 at a time with -parallel=3")
		if runs := strings.Count(read(t, calls), "-fuzztime=10s -parallel=3 "); runs != 3 {
			t.Errorf("%d runs with 3 workers for 10s, want 3:\n%s", runs, read(t, calls))
		}
	})
}
