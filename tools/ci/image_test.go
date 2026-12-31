package ci

import (
	"archive/tar"
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stubs puts programs in a directory that comes first in the PATH of a script. They record their
// calls in the file calls and answer from the other files of the directory.
type stubs struct {
	t   *testing.T
	dir string
}

func newStubs(t *testing.T) stubs {
	t.Helper()
	return stubs{t: t, dir: t.TempDir()}
}

func (s stubs) write(name, content string) {
	s.t.Helper()
	write(s.t, filepath.Join(s.dir, name), content, 0o700)
}

func (s stubs) calls() string {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, "calls"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func (s stubs) env(extra ...string) []string {
	s.t.Helper()
	return append([]string{"PATH=" + s.dir + ":" + os.Getenv("PATH"), "STUB=" + s.dir}, extra...)
}

const dockerStub = `#!/usr/bin/env bash
printf 'docker %s\n' "$*" >>"$STUB/calls"
case $1 in
image) [[ -f $STUB/config.json ]] || exit 1; cat "$STUB/config.json" ;;
run)
  [[ ${!#} == version ]] || { echo container1; exit; }
  [[ -s $STUB/version ]] || exit 1
  cat "$STUB/version"
  ;;
create) echo created1 ;;
export) while [[ $1 != -o ]]; do shift; done; cp "$STUB/fs.tar" "$2" ;;
port) grep -qx true "$STUB/running" || exit 1; echo 127.0.0.1:4711 ;;
logs) [[ ! -f $STUB/logs ]] || cat "$STUB/logs" ;;
inspect) if [[ $* == *ExitCode* ]]; then cat "$STUB/exitcode"; else cat "$STUB/running"; fi ;;
esac
`

const curlStub = `#!/usr/bin/env bash
printf 'curl %s\n' "$*" >>"$STUB/calls"
case ${!#} in
*/livez) printf '%s' "${LIVEZ:-200}" ;;
*/readyz) printf '%s' "${READYZ:-200}" ;;
*/mcp) printf '%s' "${MCP:-401}" ;;
*) exit 7 ;;
esac
`

type tarFile struct {
	name, content string
	mode          int64
}

func tarball(t *testing.T, files []tarFile) string {
	t.Helper()
	var buffer bytes.Buffer
	w := tar.NewWriter(&buffer)
	for _, f := range files {
		header := &tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.content))}
		if err := w.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

// The program of the image, a script of its base that nothing can run, and a file that Docker adds.
func imageFiles(more ...tarFile) []tarFile {
	return append([]tarFile{
		{name: "usr/local/bin/permit-mcp", content: "\x7fELF", mode: 0o555},
		{name: "etc/update-motd.d/10-uname", content: "#!/bin/sh\n", mode: 0o755},
		{name: "etc/passwd", content: "root:x:0:0\n", mode: 0o644},
		{name: ".dockerenv", mode: 0o755},
	}, more...)
}

const (
	goodUser = `"User":"65532:65532"`
	goodEnv  = `"Env":["PATH=/usr/bin","SSL_CERT_FILE=/etc/ssl/certs/ca.crt",` +
		`"PERMIT_MCP_LISTEN=:8080"]`
	goodRun = `"Entrypoint":["/usr/local/bin/permit-mcp"],"Cmd":["http"]`
)

func TestCheckImage(t *testing.T) {
	config := func(parts ...string) string { return "{" + strings.Join(parts, ",") + "}" }
	// %commit is the short hash of the commit that the check is told.
	const version = "permit-mcp v2.0.0-20261223154003-%commit\n"
	tests := []struct {
		name  string
		files map[string]string
		env   []string
		tag   string
		code  int
		want  string
	}{
		{name: "a good image", code: 0, want: "the image passed every check"},
		{
			name: "root by number", code: 1, want: "runs as",
			files: map[string]string{"config.json": config(`"User":"0"`, goodEnv, goodRun)},
		},
		{
			name: "no user", code: 1, want: "runs as",
			files: map[string]string{"config.json": config(`"User":""`, goodEnv, goodRun)},
		},
		{
			name: "a user name", code: 1, want: "runs as",
			files: map[string]string{"config.json": config(`"User":"nonroot"`, goodEnv, goodRun)},
		},
		{
			name: "a setting too many", code: 1, want: "PERMIT_API_KEY",
			files: map[string]string{"config.json": config(goodUser, goodRun, `"Env":["`+
				`PERMIT_MCP_LISTEN=:8080","PERMIT_API_KEY=permit_key_FAKE"]`)},
		},
		{
			name: "the loopback address", code: 1, want: "PERMIT_MCP_LISTEN",
			files: map[string]string{"config.json": config(goodUser, goodRun,
				`"Env":["PERMIT_MCP_LISTEN=127.0.0.1:8080"]`)},
		},
		{
			name: "no listen address", code: 1, want: "PERMIT_MCP_LISTEN",
			files: map[string]string{"config.json": config(goodUser, goodRun, `"Env":[]`)},
		},
		{
			name: "a shell as the entrypoint", code: 1, want: "entrypoint",
			files: map[string]string{"config.json": config(goodUser, goodEnv,
				`"Entrypoint":["/bin/sh","-c"],"Cmd":["http"]`)},
		},
		{
			name: "another default command", code: 1, want: "entrypoint",
			files: map[string]string{"config.json": config(goodUser, goodEnv,
				`"Entrypoint":["/usr/local/bin/permit-mcp"],"Cmd":["stdio"]`)},
		},
		{
			name: "a development version", code: 1, want: "does not name the commit",
			files: map[string]string{"version": "permit-mcp (devel)\n"},
		},
		{
			name: "an unknown version", code: 1, want: "does not name the commit",
			files: map[string]string{"version": "permit-mcp (unknown)\n"},
		},
		{
			name: "another commit", code: 1, want: "does not name the commit",
			files: map[string]string{
				"version": "permit-mcp v2.0.0-20261223154003-000000000000\n",
			},
		},
		{
			name: "version fails", code: 1, want: "version failed",
			files: map[string]string{"version": ""},
		},
		{
			name: "a release that is not at this commit", code: 1, want: "does not name the commit",
			files: map[string]string{"version": "permit-mcp v2.0.0\n"},
		},
		{
			name: "a release of this commit", tag: "v2.0.0", code: 0, want: "passed every check",
			files: map[string]string{"version": "permit-mcp v2.0.0\n"},
		},
		{
			name: "a changed checkout on a laptop", code: 0, want: "passed every check",
			files: map[string]string{"version": strings.TrimSpace(version) + "+dirty\n"},
		},
		{
			name: "a changed checkout in CI", code: 1, want: "changed checkout",
			env:   []string{"CI=true"},
			files: map[string]string{"version": strings.TrimSpace(version) + "+dirty\n"},
		},
		{
			name: "a shell", code: 1, want: "bin/sh",
			files: map[string]string{"fs.tar": tarball(t,
				imageFiles(tarFile{name: "bin/sh", content: "\x7fELF", mode: 0o755}))},
		},
		{
			name: "a shell that can only be run", code: 1, want: "bin/sh",
			files: map[string]string{"fs.tar": tarball(t,
				imageFiles(tarFile{name: "bin/sh", content: "\x7fELF", mode: 0o111}))},
		},
		{
			name: "no server", code: 1, want: "programs",
			files: map[string]string{"fs.tar": tarball(t, imageFiles()[1:])},
		},
		{
			// Its log says why, such as a write to the read-only filesystem.
			name: "a server that exits at once", code: 1,
			want: "permit-mcp: read-only file system",
			files: map[string]string{
				"running": "false\n", "logs": "permit-mcp: read-only file system\n",
			},
		},
		{name: "not ready", code: 1, want: "/readyz answered 503", env: []string{"READYZ=503"}},
		{name: "no token needed", code: 1, want: "/mcp answered 200", env: []string{"MCP=200"}},
		{
			name: "killed, not stopped", code: 1, want: "exit code 137",
			files: map[string]string{"exitcode": "137\n"},
		},
		{
			name: "no such image", code: 2, want: "could not run",
			files: map[string]string{"config.json": ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			commit := r.commit()
			if tt.tag != "" {
				r.git("tag", tt.tag)
			}
			s := newStubs(t)
			s.write("docker", dockerStub)
			s.write("curl", curlStub)
			files := map[string]string{
				"config.json": config(goodUser, goodEnv, goodRun),
				"version":     version,
				"fs.tar":      tarball(t, imageFiles()),
				"running":     "true\n",
				"exitcode":    "0\n",
			}
			maps.Copy(files, tt.files)
			for name, content := range files {
				if name != "config.json" || content != "" {
					s.write(name, strings.ReplaceAll(content, "%commit", commit[:12]))
				}
			}
			r.script(s.env(tt.env...), "check-image.sh", "img", commit).want(t, tt.code, tt.want)
		})
	}
}

// TestCheckImageRunsLockedDown keeps the flags of the container that the check starts: without
// them it would not check that the image works with them.
func TestCheckImageRunsLockedDown(t *testing.T) {
	r := newRepository(t)
	commit := r.commit()
	s := newStubs(t)
	s.write("docker", dockerStub)
	s.write("curl", curlStub)
	s.write("config.json", "{"+goodUser+","+goodEnv+","+goodRun+"}")
	s.write("version", "permit-mcp v2.0.0-20261223154003-"+commit[:12]+"\n")
	s.write("fs.tar", tarball(t, imageFiles()))
	s.write("running", "true\n")
	s.write("exitcode", "0\n")
	r.script(s.env(), "check-image.sh", "img", commit).want(t, 0, "passed every check")

	var server string
	for line := range strings.SplitSeq(s.calls(), "\n") {
		if strings.HasPrefix(line, "docker create --read-only") {
			server = line
		}
	}
	for _, flag := range []string{"--read-only", "--cap-drop=ALL", "no-new-privileges"} {
		if !strings.Contains(server, flag) {
			t.Errorf("the server runs without %s: %q", flag, server)
		}
	}
	for _, flag := range []string{"--user", "--privileged", "--cap-add"} {
		if strings.Contains(server, flag) {
			t.Errorf("the server runs with %s, so the image is not checked as it is: %q", flag,
				server)
		}
	}
	inOrder(t, s.calls(), "docker stop -t 60 ", "docker inspect --format {{.State.ExitCode}}")
	if !strings.Contains(s.calls(), "Host: mcp.example.test") {
		t.Error("/mcp is not asked for under the host of the server's URL")
	}
}

// TestCheckImageRelease: the image of a release names that release, and not another one of the
// same commit.
func TestCheckImageRelease(t *testing.T) {
	for release, want := range map[string]struct {
		code   int
		output string
	}{
		"v2.0.0":      {0, "passed every check"},
		"v2.0.0-rc.1": {1, "not the release v2.0.0-rc.1"},
		"v2.01.0":     {1, "not the release v2.01.0"},
	} {
		t.Run(release, func(t *testing.T) {
			r := newRepository(t)
			commit := r.commit()
			r.git("tag", "v2.0.0-rc.1")
			r.git("tag", "v2.0.0")
			s := checkStubs(t, dockerStub)
			s.write("version", "permit-mcp v2.0.0\n")
			r.script(s.env(), "check-image.sh", "img", commit, release).
				want(t, want.code, want.output)
		})
	}
}

// TestCheckImageCleansUp: a server that does not start is removed too, and a container that
// cannot be removed does not fail an image that passed.
func TestCheckImageCleansUp(t *testing.T) {
	t.Run("a server that does not start", func(t *testing.T) {
		r := newRepository(t)
		commit := r.commit()
		stub := strings.Replace(dockerStub, "case $1 in\n", `case $1 in
start) exit 125 ;;
create) [[ $* != *--publish* ]] || { echo server1; exit; }; echo created1; exit ;;
`, 1)
		s := checkStubs(t, stub)
		s.write("version", "permit-mcp v2.0.0-20261223154003-"+commit[:12]+"\n")
		r.script(s.env(), "check-image.sh", "img", commit).want(t, 2, "starting the server failed")
		inOrder(t, s.calls(), "docker rm --force --volumes created1 server1")
	})
	t.Run("a container that cannot be removed", func(t *testing.T) {
		r := newRepository(t)
		commit := r.commit()
		stub := strings.Replace(dockerStub, "case $1 in\n", "case $1 in\nrm) exit 1 ;;\n", 1)
		s := checkStubs(t, stub)
		s.write("version", "permit-mcp v2.0.0-20261223154003-"+commit[:12]+"\n")
		r.script(s.env(), "check-image.sh", "img", commit).want(t, 0, "was not removed")
	})
}

// checkStubs stands in for Docker and curl with a good image; a test writes its version.
func checkStubs(t *testing.T, docker string) stubs {
	t.Helper()
	s := newStubs(t)
	s.write("docker", docker)
	s.write("curl", curlStub)
	s.write("config.json", "{"+goodUser+","+goodEnv+","+goodRun+"}")
	s.write("fs.tar", tarball(t, imageFiles()))
	s.write("running", "true\n")
	s.write("exitcode", "0\n")
	return s
}

// TestCheckImageTakesAFullCommit: a short or a symbolic name would compare with any version.
func TestCheckImageTakesAFullCommit(t *testing.T) {
	r := newRepository(t)
	s := newStubs(t)
	s.write("docker", dockerStub)
	r.script(s.env(), "check-image.sh", "img", "HEAD").want(t, 2, "usage")
	if calls := s.calls(); calls != "" {
		t.Errorf("Docker was called:\n%s", calls)
	}
}

// cosignStub signs nothing: a reference is signed when it is $SIGNED. The first $UNANSWERED times
// it says that there is no signature, as cosign does when a registry fails to answer it.
const cosignStub = `#!/usr/bin/env bash
printf 'cosign %s\n' "$*" >>"$STUB/calls"
case $1 in
sign) [[ -z ${SIGN_FAILS:-} ]] ;;
generate-key-pair) touch "$3.key" "$3.pub" ;;
signing-config) while [[ $1 != --out ]]; do shift; done; echo '{}' >"$2" ;;
verify)
  [[ -z ${ACCEPT_ALL:-} ]] || exit 0
  if [[ -n ${NETWORK_DOWN:-} && ${!#} != "$SIGNED" ]]; then
    echo "Error: dial tcp: connection refused"
    exit 1
  fi
  [[ ${!#} == "$SIGNED" && -z ${REJECT_ALL:-} &&
    $(grep -c '^cosign verify ' "$STUB/calls") -gt ${UNANSWERED:-0} ]] ||
    { echo "Error: ${REASON:-no signatures found}"; exit 10; }
  ;;
esac
`

var (
	signedRef = "127.0.0.1:5000/permit-mcp@sha256:" + strings.Repeat("a", 64)
	otherRef  = "127.0.0.1:5000/permit-mcp@sha256:" + strings.Repeat("b", 64)
)

// sleepStub records how long a script would wait, and does not wait.
const sleepStub = `#!/bin/sh
echo "sleep $*" >>"$STUB/calls"
`

// waited checks that the scripts waited 5 seconds between the tries of a verifier that answered the
// fifth time. Without a pause, all of them would fall into the same moment.
func waited(t *testing.T, calls string) {
	t.Helper()
	if got := strings.Count(calls, "sleep 5\n"); got != 4 {
		t.Errorf("waited %d times for 5 seconds, want 4:\n%s", got, calls)
	}
}

func signing(t *testing.T) (repository, stubs) {
	t.Helper()
	r := newRepository(t)
	s := newStubs(t)
	s.write("sleep", sleepStub)
	r.write("bin/cosign", cosignStub, 0o700)
	return r, s
}

func TestSignWithAThrowawayKey(t *testing.T) {
	tests := []struct {
		name, env string
		code      int
		want      string
	}{
		{"signed", "", 0, "verified"},
		{"a registry that gives the signature late", "UNANSWERED=4", 0, "verified"},
		{"any digest passes", "ACCEPT_ALL=1", 1, "another digest"},
		{"the signed digest fails", "REJECT_ALL=1", 1, "does not verify"},
		{"the other digest cannot be checked", "NETWORK_DOWN=1", 2, "could not be checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, s := signing(t)
			env := s.env("SIGNED="+signedRef, tt.env)
			r.script(env, "image.sh", "sign", "key", signedRef, otherRef).want(t, tt.code, tt.want)
			calls := s.calls()
			if tt.env == "UNANSWERED=4" {
				waited(t, calls)
			}
			// The signing config names no transparency log, so nothing is published.
			if !strings.Contains(calls, "cosign signing-config create --out") ||
				!strings.Contains(calls, "--signing-config") || strings.Contains(calls, "rekor") {
				t.Errorf("signing with a key may reach a transparency log:\n%s", calls)
			}
			if strings.Contains(calls, "--oidc") {
				t.Errorf("signing with a key asks for an identity:\n%s", calls)
			}
		})
	}
}

func TestSignKeylessly(t *testing.T) {
	actions := []string{
		"GITHUB_ACTIONS=true",
		"GITHUB_WORKFLOW_REF=owner/repo/.github/workflows/ci.yml@refs/heads/main",
		"GITHUB_SHA=" + strings.Repeat("c", 40),
		"ACTIONS_ID_TOKEN_REQUEST_URL=https://token.example.test",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN=FAKE",
		"SIGNED=" + signedRef,
	}
	t.Run("in a job with an identity", func(t *testing.T) {
		r, s := signing(t)
		r.script(s.env(actions...), "image.sh", "sign", "keyless", signedRef, otherRef).
			want(t, 0, "verified")
		calls := s.calls()
		for _, want := range []string{
			"cosign sign --yes --oidc-provider github-actions " + signedRef,
			"--certificate-identity " +
				"https://github.com/owner/repo/.github/workflows/ci.yml@refs/heads/main",
			"--certificate-oidc-issuer https://token.actions.githubusercontent.com",
			"--certificate-github-workflow-sha " + strings.Repeat("c", 40),
		} {
			if !strings.Contains(calls, want) {
				t.Errorf("cosign is not called with %q:\n%s", want, calls)
			}
		}
	})
	// cosign would open a browser to sign, and publish the email address of whoever signs in.
	for name, without := range map[string]string{
		"outside GitHub Actions": "GITHUB_ACTIONS=",
		"without id-token":       "ACTIONS_ID_TOKEN_REQUEST_URL=",
		"without the token":      "ACTIONS_ID_TOKEN_REQUEST_TOKEN=",
	} {
		t.Run(name, func(t *testing.T) {
			r, s := signing(t)
			env := s.env(append(append([]string{}, actions...), without)...)
			r.script(env, "image.sh", "sign", "keyless", signedRef, otherRef).
				want(t, 2, "only in a GitHub Actions job")
			if calls := s.calls(); calls != "" {
				t.Errorf("cosign was called:\n%s", calls)
			}
		})
	}
}

func TestSignOnlyByDigest(t *testing.T) {
	for _, ref := range []string{"127.0.0.1:5000/permit-mcp:latest", "permit-mcp@sha256:abc", ""} {
		r, s := signing(t)
		r.script(s.env(), "image.sh", "sign", "key", ref, otherRef).want(t, 2, "digest")
		r.script(s.env(), "image.sh", "sign", "key", signedRef, ref).want(t, 2, "digest")
		if calls := s.calls(); calls != "" {
			t.Errorf("cosign was called for %q:\n%s", ref, calls)
		}
	}
	r, s := signing(t)
	r.script(s.env(), "image.sh", "sign", "key", signedRef, signedRef).want(t, 2, "another digest")
}

// TestPublishRefuses keeps a publish from running by accident, on a laptop or for a pull request.
func TestPublishRefuses(t *testing.T) {
	actions := []string{"GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=push"}
	for name, env := range map[string][]string{
		"a laptop":       nil,
		"a pull request": {"GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=pull_request", "GITHUB_REF=x"},
		"another branch": append([]string{"GITHUB_REF=refs/heads/other"}, actions...),
		"a tag of 1.x":   append([]string{"GITHUB_REF=refs/tags/v1.2.3"}, actions...),
		"half a version": append([]string{"GITHUB_REF=refs/tags/v2.0"}, actions...),
		"no version":     append([]string{"GITHUB_REF=refs/tags/v2.1.0rc1"}, actions...),
		"a manual run": {
			"GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=workflow_dispatch",
			"GITHUB_REF=refs/heads/main",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepository(t)
			r.commit()
			s := newStubs(t)
			s.write("docker", dockerStub)
			r.script(s.env(env...), "image.sh", "publish", "registry.example.test/permit-mcp").
				want(t, 2, "publish runs only")
			if calls := s.calls(); calls != "" {
				t.Errorf("publish reached Docker:\n%s", calls)
			}
		})
	}
}

// TestPublishTakesARepository: the tags of a publish are those of the commit and of the release.
func TestPublishTakesARepository(t *testing.T) {
	for _, repository := range []string{
		"registry.example.test/permit-mcp:latest", "registry.example.test/permit-mcp@sha256:abc",
		"permit-mcp", "--help", "",
	} {
		r := newRepository(t)
		s := newStubs(t)
		s.write("docker", dockerStub)
		env := s.env("GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/main")
		r.script(env, "image.sh", "publish", repository).want(t, 2, "without a tag")
		if calls := s.calls(); calls != "" {
			t.Errorf("publish to %q reached Docker:\n%s", repository, calls)
		}
	}
}

func TestImageAttestations(t *testing.T) {
	const (
		sbom       = "https://spdx.dev/Document"
		provenance = "https://slsa.dev/provenance/v1"
	)
	digest := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	platform := func(arch, c string) string {
		return `{"digest":"` + digest(c) + `","platform":{"os":"linux","architecture":"` + arch +
			`"}}`
	}
	attestation := func(of, c string) string {
		return `{"digest":"` + digest(
			c,
		) + `","platform":{"os":"unknown","architecture":"unknown"},` +
			`"annotations":{"vnd.docker.reference.type":"attestation-manifest",` +
			`"vnd.docker.reference.digest":"` + digest(
			of,
		) + `"}}`
	}
	predicates := func(types ...string) string {
		layers := make([]string, len(types))
		for i, p := range types {
			layers[i] = `{"annotations":{"in-toto.io/predicate-type":"` + p + `"}}`
		}
		return `{"layers":[` + strings.Join(layers, ",") + `]}`
	}
	index := func(manifests ...string) string {
		return `{"manifests":[` + strings.Join(manifests, ",") + `]}`
	}
	both := []string{
		platform("amd64", "1"), platform("arm64", "2"),
		attestation("1", "3"), attestation("2", "4"),
	}
	tests := []struct {
		name, index, first, second string
		code                       int
		want                       string
	}{
		{
			"both", index(both...), predicates(sbom, provenance), predicates(provenance, sbom),
			0, "SBOM and provenance",
		},
		{
			"no SBOM", index(both...), predicates(sbom, provenance), predicates(provenance),
			1, "linux/arm64 has no SBOM",
		},
		{
			"no provenance", index(both...), predicates(sbom), predicates(sbom, provenance),
			1, "linux/amd64 has no provenance",
		},
		{
			"one architecture", index(platform("amd64", "1"), attestation("1", "3")),
			predicates(sbom, provenance), "", 1, "not for linux/amd64 and linux/arm64",
		},
		{
			"no attestations", index(platform("amd64", "1"), platform("arm64", "2")), "", "",
			1, "linux/amd64 has no SBOM",
		},
		{"no index", `{"layers":[]}`, "", "", 1, "not for linux/amd64 and linux/arm64"},
		{"no answer", "", "", "", 2, "could not"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			s := newStubs(t)
			r.write("bin/buildx", `#!/usr/bin/env bash
case ${!#} in
*@sha256:a*) file=index ;;
*@sha256:3*) file=first ;;
*@sha256:4*) file=second ;;
esac
[[ -s $STUB/$file ]] && cat "$STUB/$file"
`, 0o700)
			s.write("index", tt.index)
			s.write("first", tt.first)
			s.write("second", tt.second)
			r.script(s.env(), "image.sh", "attested", signedRef).want(t, tt.code, tt.want)
		})
	}
}

// trivyStub writes $REPORT to the path after --output.
const trivyStub = `#!/usr/bin/env bash
printf 'trivy %s\n' "$*" >>"$STUB/calls"
while [[ $1 != --output ]]; do shift; done
cp "$STUB/${REPORT:-report}" "$2"
`

func TestScanImage(t *testing.T) {
	result := func(target, class, vulnerabilities string) string {
		return `{"Target":"` + target + `","Class":"` + class + `","Packages":[{"Name":"p"}],` +
			`"Vulnerabilities":[` + vulnerabilities + `]}`
	}
	vulnerability := func(severity, fixed string) string {
		return `{"VulnerabilityID":"CVE-1","PkgName":"p","InstalledVersion":"1","Severity":"` +
			severity + `","FixedVersion":"` + fixed + `"}`
	}
	system := func(v string) string { return result("image.tar (debian 13)", "os-pkgs", v) }
	server := func(v string) string { return result("usr/local/bin/permit-mcp", "lang-pkgs", v) }
	report := func(results ...string) string {
		return `{"Results":[` + strings.Join(results, ",") + `]}`
	}
	tests := []struct {
		name, report string
		code         int
		want         string
	}{
		{"clean", report(system(""), server("")), 0, "0 high and 0 critical"},
		{
			"a fix in the base", report(system(vulnerability("HIGH", "2")), server("")),
			1, "HIGH image.tar (debian 13): CVE-1 p 1, fixed in 2",
		},
		{
			"a fix in a module", report(system(""), server(vulnerability("CRITICAL", "2"))),
			1, "CRITICAL usr/local/bin/permit-mcp: CVE-1",
		},
		{
			"no fix yet", report(system(vulnerability("HIGH", "")), server("")),
			0, "no fix yet",
		},
		{"no packages of the base", report(server("")), 2, "did not scan"},
		{"no server", report(system("")), 2, "did not scan"},
		{"nothing", `{}`, 2, "did not scan"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepository(t)
			s := newStubs(t)
			r.write("bin/trivy", trivyStub, 0o700)
			r.write("image.tar", "an image", 0o600)
			s.write("report", tt.report)
			r.script(s.env(), "scan-vulnerabilities.sh", "--image", "image.tar").
				want(t, tt.code, tt.want)
			if !strings.Contains(s.calls(), "--severity HIGH,CRITICAL ") {
				t.Errorf("Trivy is not asked for the high and critical findings:\n%s", s.calls())
			}
		})
	}
	r := newRepository(t)
	r.write("bin/trivy", trivyStub, 0o700)
	r.script(nil, "scan-vulnerabilities.sh", "--image", "missing.tar").want(t, 2, "no image")
}

// publishStubs stand in for Docker, Go and the tools of a whole run. Each records its calls.
var publishStubs = map[string]string{
	"docker": `#!/usr/bin/env bash
printf 'docker %s\n' "$*" >>"$STUB/calls"
case $1 in
version) [[ -z ${NO_DOCKER:-} ]] && echo linux/amd64 ;;
port) echo 127.0.0.1:4711 ;;
save) : >"$3" ;;
cp) [[ -z ${NO_COPY:-} ]] && echo "the files of $2" ;;
esac
`,
	"go": `#!/usr/bin/env bash
[[ $3 != mod ]] || echo '{"Toolchain":"go1.27.5"}'
`,
	"curl": "#!/usr/bin/env bash\n",
	"buildx": `#!/usr/bin/env bash
printf 'buildx %s\n' "$*" >>"$STUB/calls"
case $1 in
build)
  while [[ $1 != --metadata-file ]]; do shift; done
  printf '{"containerimage.digest":"%s"}' "${SIGNED#*@}" >"$2"
  ;;
imagetools)
  [[ $2 == inspect ]] || exit 0
  if [[ ${!#} != *@* ]]; then
    [[ -z ${REGISTRY_DOWN:-} ]] || { echo "ERROR: connection refused" >&2; exit 1; }
    [[ -n ${PUBLISHED:-} ]] || { echo "ERROR: ${!#}: not found" >&2; exit 1; }
    echo "$PUBLISHED"
    exit
  fi
  if [[ ${!#} == *"${SIGNED#*@}" ]]; then cat "$STUB/index"; else cat "$STUB/attestation"; fi
  ;;
esac
`,
}

// The repository that the tests publish to, the one in the registry of a run, and the digests of
// the image and of its platforms.
const (
	publicImage = "registry.example.test/permit-mcp"
	ofTheRun    = "127.0.0.1:4711/permit-mcp"
)

var (
	index = "@sha256:" + strings.Repeat("a", 64)
	amd64 = ofTheRun + "@sha256:" + strings.Repeat("1", 64)
	arm64 = ofTheRun + "@sha256:" + strings.Repeat("2", 64)
)

// image runs image.sh with args as a push of ref would, and returns the calls of the stand-ins and
// the commit. The image is signed when signed is signed.
func image(
	t *testing.T, ref, signed string, args []string, env ...string,
) (result, string, string) {
	t.Helper()
	digest := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	manifest := func(arch, c, of string) string {
		return `{"digest":"` + digest(c) + `","platform":{"os":"linux","architecture":"` + arch +
			`"}},{"digest":"` + digest(of) +
			`","platform":{"os":"unknown","architecture":"unknown"},` +
			`"annotations":{"vnd.docker.reference.type":"attestation-manifest",` +
			`"vnd.docker.reference.digest":"` + digest(c) + `"}}`
	}
	result := func(target, class string) string {
		return `{"Target":"` + target + `","Class":"` + class + `","Packages":[{"Name":"p"}]}`
	}
	r := newRepository(t)
	s := newStubs(t)
	for name, content := range publishStubs {
		if name == "buildx" {
			r.write("bin/"+name, content, 0o700)
		} else {
			s.write(name, content)
		}
	}
	s.write("sleep", sleepStub)
	r.write("bin/cosign", cosignStub, 0o700)
	r.write("bin/trivy", trivyStub, 0o700)
	r.write(".github/scripts/check-image.sh", `#!/usr/bin/env bash
printf 'check-image.sh %s\nCI=%s\n' "$*" "${CI:-}" >>"$STUB/calls"
[[ -z ${CHECK_FAILS:-} ]]
`, 0o700)
	commit := r.commit()
	s.write("index", `{"manifests":[`+manifest("amd64", "1", "3")+","+manifest("arm64", "2", "4")+
		`]}`)
	s.write("attestation", `{"layers":[`+
		`{"annotations":{"in-toto.io/predicate-type":"https://spdx.dev/Document"}},`+
		`{"annotations":{"in-toto.io/predicate-type":"https://slsa.dev/provenance/v1"}}]}`)
	s.write("report", `{"Results":[`+result("image (debian 13)", "os-pkgs")+","+
		result("usr/local/bin/permit-mcp", "lang-pkgs")+`]}`)
	s.write("vulnerable", `{"Results":[`+result("image (debian 13)", "os-pkgs")+","+
		`{"Target":"usr/local/bin/permit-mcp","Class":"lang-pkgs","Packages":[{"Name":"p"}],`+
		`"Vulnerabilities":[{"VulnerabilityID":"CVE-1","PkgName":"p","InstalledVersion":"1",`+
		`"Severity":"HIGH","FixedVersion":"2"}]}]}`)
	env = s.env(append([]string{
		"GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=push", "GITHUB_REF=" + ref,
		"GITHUB_SERVER_URL=https://github.example.test", "GITHUB_REPOSITORY=o/r",
		"GITHUB_RUN_ID=7", "GITHUB_RUN_ATTEMPT=2", "GITHUB_SHA=" + commit,
		"GITHUB_WORKFLOW_REF=o/r/.github/workflows/ci.yml@" + ref,
		"ACTIONS_ID_TOKEN_REQUEST_URL=https://token.example.test",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN=FAKE",
		"SIGNED=" + signed,
	}, env...)...)
	got := r.script(env, "image.sh", args...)
	return got, s.calls(), commit
}

// inOrder fails unless each of wants is in calls after the one before it.
func inOrder(t *testing.T, calls string, wants ...string) {
	t.Helper()
	rest := calls
	for _, want := range wants {
		_, after, found := strings.Cut(rest, want)
		if !found {
			t.Fatalf("no call %q after the ones before it:\n%s", want, calls)
		}
		rest = after
	}
}

// TestPublish keeps that a tag that people use names a signed image only, that both platforms of it
// are scanned and the one of Docker is started, and that its provenance leaves out the event of the
// run, which holds the name and the email address of whoever pushed.
func TestPublish(t *testing.T) {
	args := []string{"publish", publicImage}
	for ref, tag := range map[string]string{
		"refs/heads/main": "sha-", "refs/tags/v2.0.0": "v2.0.0",
	} {
		t.Run(ref, func(t *testing.T) {
			got, calls, commit := image(t, ref, publicImage+index, args)
			got.want(t, 0, "verified")
			if tag == "sha-" {
				tag += commit
			}
			release := ""
			if version, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
				release = " " + version
			}
			checked := "check-image.sh " + amd64 + " " + commit + release + "\n"
			inOrder(t, calls,
				"provenance-add-gha=false",
				"docker pull --quiet "+amd64,
				checked, "docker save", amd64, "trivy image",
				"docker pull --quiet "+arm64, "docker save", arm64, "trivy image",
				"buildx imagetools create --tag "+publicImage+":sha-"+commit+"-7-2 "+ofTheRun+index,
				"cosign sign --yes --oidc-provider github-actions "+publicImage+index,
				"buildx imagetools create --tag "+publicImage+":"+tag+" "+publicImage+index+"\n",
			)
		})
	}
	t.Run("signing fails", func(t *testing.T) {
		got, calls, commit := image(t, "refs/heads/main", publicImage+index, args, "SIGN_FAILS=1")
		got.want(t, 2, "signing")
		if strings.Contains(calls, publicImage+":sha-"+commit+" ") {
			t.Errorf("an unsigned image got its tag:\n%s", calls)
		}
	})
}

// TestPublishNeverMovesAVersion: another run would build an image with other provenance, and so
// with another digest.
func TestPublishNeverMovesAVersion(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	tests := []struct {
		name string
		env  []string
		code int
		want string
	}{
		{"this workflow published it", []string{"PUBLISHED=" + digest}, 0, "is there already"},
		{
			"a registry that gives the signature late",
			[]string{"PUBLISHED=" + digest, "UNANSWERED=4"},
			0, "is there already",
		},
		{
			"without a signature",
			[]string{"PUBLISHED=" + digest, "REJECT_ALL=1"},
			1, "is not signed by this workflow",
		},
		{
			"signed by another workflow",
			[]string{
				"PUBLISHED=" + digest, "REJECT_ALL=1",
				"REASON=no matching attestations: failed to verify certificate identity",
			},
			1, "is not signed by this workflow",
		},
		{
			"signed for another commit",
			[]string{
				"PUBLISHED=" + digest,
				"REJECT_ALL=1",
				"REASON=no matching signatures: expected GithubWorkflowSHA to be another",
			},
			1,
			"is not signed by this workflow",
		},
		{
			"the signature cannot be read",
			[]string{"PUBLISHED=" + digest, "SIGNED=" + otherRef, "NETWORK_DOWN=1"},
			2, "could not be checked",
		},
		{"the registry does not answer", []string{"REGISTRY_DOWN=1"}, 2, "could not run"},
		{"an answer without a digest", []string{"PUBLISHED=nothing"}, 2, "could not run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, calls, commit := image(t, "refs/tags/v2.0.0", publicImage+index,
				[]string{"publish", publicImage}, tt.env...)
			got.want(t, tt.code, tt.want)
			if strings.Contains(calls, "imagetools create") ||
				strings.Contains(calls, "cosign sign ") {
				t.Errorf("the image was published again:\n%s", calls)
			}
			if tt.code != 0 {
				return
			}
			if slices.Contains(tt.env, "UNANSWERED=4") {
				waited(t, calls)
			}
			inOrder(t, calls, "cosign verify --certificate-identity "+
				"https://github.com/o/r/.github/workflows/ci.yml@refs/tags/v2.0.0 ",
				"--certificate-github-workflow-sha "+commit+" "+publicImage+"@"+digest)
		})
	}
}

// TestSave keeps that an image for an internal server is checked as one that is published, and that
// it leaves its run only in the file: nothing is pushed or signed, as Sigstore's log is public.
func TestSave(t *testing.T) {
	file := filepath.Join(t.TempDir(), "image.tar")
	save := func(t *testing.T, args []string, env ...string) (result, string, string) {
		t.Helper()
		env = append(env, "GITHUB_EVENT_NAME=workflow_dispatch")
		return image(t, "refs/heads/main", ofTheRun+index, args, env...)
	}

	got, calls, commit := save(t, []string{"save", file})
	got.want(t, 0, file+" has sha-"+commit+index+"\n")
	inOrder(t, calls,
		"provenance-add-gha=false",
		// Whatever runs it, a changed checkout is refused: save names its commit.
		"check-image.sh "+amd64+" "+commit+"\nCI=true\n", "docker save", amd64, "trivy image",
		"docker save", arm64, "trivy image",
		"docker cp ", "-registry:/var/lib/registry -\n",
	)
	for _, never := range []string{"cosign", "imagetools create"} {
		if strings.Contains(calls, never) {
			t.Errorf("save ran %s:\n%s", never, calls)
		}
	}
	saved, err := os.ReadFile(file)
	if err != nil || !strings.HasSuffix(string(saved), "-registry:/var/lib/registry\n") {
		t.Errorf("the file has %q, want the files of the registry: %v", saved, err)
	}

	for name, args := range map[string][]string{
		"no file": {"save"}, "two files": {"save", file, file}, "an empty name": {"save", ""},
	} {
		t.Run(name, func(t *testing.T) {
			refused, calls, _ := save(t, args)
			refused.want(t, 2, "usage: ")
			if calls != "" {
				t.Errorf("something ran:\n%s", calls)
			}
		})
	}
	got, _, _ = save(t, []string{"save", file}, "NO_COPY=1")
	got.want(t, 2, "could not be saved")
	if strings.Contains(got.output, " has sha-") {
		t.Errorf("save names an image that it did not save:\n%s", got.output)
	}
}

// TestNoImageLeavesUnchecked keeps that an image that fails its check or its scan is not published,
// signed or saved.
func TestNoImageLeavesUnchecked(t *testing.T) {
	file := filepath.Join(t.TempDir(), "image.tar")
	for _, args := range [][]string{{"publish", publicImage}, {"save", file}, {"check"}} {
		for _, failure := range []string{"CHECK_FAILS=1", "REPORT=vulnerable"} {
			t.Run(args[0]+" "+failure, func(t *testing.T) {
				got, calls, _ := image(t, "refs/heads/main", publicImage+index, args, failure)
				got.want(t, 1, "")
				inOrder(t, calls, "check-image.sh ")
				for _, never := range []string{"imagetools create", "cosign sign", "docker cp"} {
					if strings.Contains(calls, never) {
						t.Errorf("%s ran after the failure:\n%s", never, calls)
					}
				}
			})
		}
	}
}

// TestCheck keeps that the image of a pull request is checked and signed as one that is published,
// but with a key of its run, and that it stays there.
func TestCheck(t *testing.T) {
	args := []string{"check"}
	got, calls, commit := image(t, "refs/heads/main", ofTheRun+index, args)
	got.want(t, 0, "verified")
	inOrder(t, calls,
		"check-image.sh "+amd64+" "+commit+"\n", "docker save", amd64, "trivy image",
		"docker save", arm64, "trivy image",
		"cosign sign --yes --key ",
	)
	if strings.Contains(calls, "imagetools create") {
		t.Errorf("the image is copied:\n%s", calls)
	}
	got, _, _ = image(t, "refs/heads/main", ofTheRun+index, args, "NO_DOCKER=1")
	got.want(t, 2, "Docker does not answer")
}
