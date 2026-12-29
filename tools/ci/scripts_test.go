package ci

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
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

// curl and privateKey put a secret together here, so that no scan of this repository finds it.
func curl(option string) string {
	return "curl " + option + " https://example.com/\n"
}

func privateKey(kind, content string) string {
	return "-----BEGIN " + kind + " KEY-----\n" + content + "\n-----END " + kind + " KEY-----\n"
}

// TestDocsSamples checks that the samples of the public docs pass in the folder of their text only,
// and that any other value is reported there too.
func TestDocsSamples(t *testing.T) {
	type secret struct{ rule, text string }
	const (
		header     = "curl-auth-header"
		user       = "curl-auth-user"
		generic    = "generic-api-key"
		private    = "private-key"
		docsHeader = "docs-curl-auth-header"
		docsUser   = "docs-curl-auth-user"
		docsKey    = "docs-private-key"
		cut        = "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAA"
		john       = "-u 'john@permit.io:only-for-this-test'"
		admin      = "-u 'admin:not-a-sample'"
		yourKey    = "-H 'Authorization: Bearer YOUR_API_KEY'"
		basic      = "-H 'Authorization: Basic YWRtaW46bm90LWEtc2FtcGxl'"
		folder     = "internal/docs/content/sdk/"
	)
	bearer := func(token string) string { return curl("-H 'Authorization: Bearer " + token + "'") }
	body := strings.Repeat("aB3", 30)
	placeholder := privateKey("PRIVATE", "[Your private key content]")
	samples := []secret{
		{user, curl(john)},
		{user, curl("-u 'jane@permit.io:only-for-this-test'")},
		{generic, "permitio_authzen:" + "evaluations/2 sends several evaluations\n"},
		// Too short to be a finding of private-key alone, which reads on to the next key.
		{private, placeholder + privateKey("PUBLIC", "a")},
		{
			private,
			privateKey("OPENSSH PRIVATE", "[Your SSH private key]") + privateKey("PUBLIC", "a"),
		},
		{private, privateKey("OPENSSH PRIVATE", cut+"...")},
	}
	others := []secret{
		{docsHeader, bearer("not-a-sample")},
		{docsUser, curl("-u 'john@permit.io:not-a-sample'")},
		{docsUser, curl("-u username:password!not-a-sample")},
		{docsUser, curl(`-u "not-a-sample:$DEMO_PASSWORD"`)},
		// A sample must not hide the login or the header next to it. The default rules let it.
		{docsUser, "curl https://example.com/ \\\n  " + admin + "\n" + curl(john)},
		{docsUser, curl(admin + " " + john)},
		{docsUser, curl(john + " --user=admin:not-a-sample")},
		{docsHeader, curl(yourKey + " " + basic)},
		{docsHeader, curl(yourKey + " " + `--header "X-Api-Key: not-a-sample"`)},
		{generic, "api_" + "key = " + "q7Zx9LmB2vTn8KrW\n"},
		{generic, "permitio_authzen:" + "evaluations/2q7Zx9LmB\n"},
		{docsKey, privateKey("PRIVATE", "aB3")},
		{docsKey, privateKey("OPENSSH PRIVATE", cut+strings.Repeat("A", 40)+"...")},
		{docsKey, privateKey("PRIVATE", "[Your private key content]\n"+body)},
		{"permit-api-key", plantedKey() + "\n"},
	}
	for _, token := range []string{
		"API_SECRET_KEY", "YOUR_API_KEY", "YOUR_PERMIT_KEY", "permit_env_api_key", "john-token",
		"johns-session", "janes-session", "session-of-john", "session-of-jane", "demo-john",
		"demo-jane",
	} {
		samples = append(samples, secret{header, bearer(token)})
		others = append(others, secret{docsHeader, bearer("my-" + token)})
		others = append(others, secret{docsHeader, bearer(token + "-1")})
	}
	// Nor may it hide the key behind it.
	for _, hidden := range []string{
		privateKey("RSA PRIVATE", body),
		strings.ReplaceAll(privateKey("PGP PRIVATE", body), "KEY--", "KEY BLOCK--"),
		strings.Replace(privateKey("PRIVATE", body), "END PRIVATE KEY", "END CERTIFICATE", 1),
		strings.Split(privateKey("PRIVATE", body), "-----END")[0],
	} {
		others = append(others, secret{docsKey, placeholder + hidden})
	}
	// In another folder only the default rules find these, not the docs- rules too.
	elsewhere := slices.Concat(samples, []secret{
		{header, bearer("not-a-sample")},
		{user, curl(admin)},
		{private, privateKey("RSA PRIVATE", body)},
	})
	// The default rules skip these logins, but the rules of the folder have to accept them.
	inFolder := slices.Concat(samples, []secret{
		{docsUser, curl("-u username:password")},
		{docsUser, curl(`-u "john@permit.io:$DEMO_PASSWORD"`)},
		{docsUser, curl(`-u "jane@permit.io:$DEMO_PASSWORD"`)},
	})
	tests := []struct {
		name, folder string
		secrets      []secret
		found        bool
	}{
		{"samples in the folder", folder, inFolder, false},
		{"samples in another folder", "other/" + folder, elsewhere, true},
		{"other values in the folder", folder, others, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, base := newScannedRepository(t)
			// One file for each, as the rules for curl match over several lines.
			for i, s := range tt.secrets {
				r.write(tt.folder+strconv.Itoa(i)+".md", s.text, 0o600)
			}
			got := r.script(nil, "scan-secrets.sh", base+".."+r.commit())
			if !tt.found {
				got.want(t, 0, "found 0 secrets")
				return
			}
			got.want(t, 1, "found "+strconv.Itoa(len(tt.secrets))+" secrets")
			for i, s := range tt.secrets {
				finding := " " + tt.folder + strconv.Itoa(i) + `\.md:\d+ ` + s.rule + "\n"
				if !regexp.MustCompile(finding).MatchString(got.output) {
					t.Errorf("the output has no line %q:\n%s", finding, got.output)
				}
			}
		})
	}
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
