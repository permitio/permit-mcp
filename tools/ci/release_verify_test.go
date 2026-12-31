package ci

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// releaseCurlStub stands in for GitHub: the files of the release, from assets.
const releaseCurlStub = `#!/usr/bin/env bash
printf 'curl %s\n' "$*" >>"$STUB/calls"
[[ -z ${NETWORK_DOWN:-} ]] || { echo "curl: (7) connection refused" >&2; exit 7; }
url=${!#}
while [[ $1 != --output ]]; do shift; done
out=$2
case $url in
https://github.com/o/r/releases/download/v*/*) from=$STUB/assets/${url##*/} ;;
*) from=/none ;;
esac
[[ -f $from ]] || { echo "curl: (22) error: 404" >&2; exit 22; }
cp "$from" "$out"
`

// signerStub is the start of the stand-ins of the verifiers. signed_by reads from the files
// <what>.identity, .issuer and .commit who signed, and compares that with the flags.
const signerStub = `#!/usr/bin/env bash
printf '%s %s\n' "${0##*/}" "$*" >>"$STUB/calls"
flag() {
  local name=$1
  shift
  while [[ $# -gt 1 ]]; do
    [[ $1 != "$name" ]] || { printf '%s' "$2"; return; }
    shift
  done
}
signed_by() {
  local what=$1 identity=$2 commit=$3
  shift 3
  [[ $(flag "$identity" "$@") == "$(cat "$STUB/$what.identity")" &&
    $(flag --certificate-oidc-issuer "$@")$(flag --cert-oidc-issuer "$@") == \
    "$(cat "$STUB/$what.issuer")" &&
    $(flag "$commit" "$@") == "$(cat "$STUB/$what.commit")" ]]
}
hash() { { sha256sum "$1" 2>/dev/null || shasum -a 256 "$1"; } | cut -d' ' -f1; }
`

const releaseCosignStub = signerStub + `
[[ -z ${TUF_DOWN:-} ]] || { echo "Error: setting trusted material: tuf refresh failed"; exit 1; }
case $1 in
verify-blob)
  signed_by blob --certificate-identity --certificate-github-workflow-sha "$@" ||
    { echo "Error: failed to verify certificate identity"; exit 1; }
  [[ $(cat "$(flag --bundle "$@")") == "$(hash "${!#}")" ]] ||
    { echo "Error: failed to verify signature"; exit 1; }
  ;;
verify)
  [[ ! -f $STUB/unsigned && ${!#} == *@sha256:* &&
    $(grep -c '^cosign verify ' "$STUB/calls") -gt ${UNANSWERED:-0} ]] ||
    { echo "Error: no signatures found"; exit 10; }
  signed_by image --certificate-identity --certificate-github-workflow-sha "$@" ||
    { echo "Error: no matching attestations: failed to verify"; exit 1; }
  ;;
*) exit 1 ;;
esac
`

const releaseGhStub = signerStub + `
[[ $1 != "${GH_DOWN:-}" ]] || { echo "error connecting to api.example.test" >&2; exit 1; }
if [[ $1 == api ]]; then
  [[ $2 == repos/o/r/releases/tags/v* ]] || exit 1
  [[ -f $STUB/release.json ]] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
  cat "$STUB/release.json"
  exit
fi
[[ $1 == attestation && $2 == verify && $(flag --repo "$@") == o/r ]] || exit 1
[[ $(flag --source-ref "$@") == refs/tags/v* ]] || exit 1
grep -qx "$(hash "$3")" "$STUB/attested" || { echo "Error: no attestations found"; exit 1; }
signed_by attest --cert-identity --source-digest "$@" ||
  { echo 'Error: verifying with issuer "sigstore.dev"'; exit 1; }
`

const releaseBuildxStub = `#!/usr/bin/env bash
printf 'buildx %s\n' "$*" >>"$STUB/calls"
ref=${!#}
case "$3 $4" in
"--format {{.Manifest.Digest}}")
  [[ -z ${REGISTRY_DOWN:-} ]] || { echo "ERROR: dial tcp: connection refused" >&2; exit 1; }
  # What GitHub's registry answers to somebody who is not signed in, for a private package. With a
  # configuration that names no registry, buildx asks the credential store of the computer.
  if [[ -n ${PRIVATE:-} ]] && grep -Eq '"auths": ?\{"' "$DOCKER_CONFIG/config.json" &&
    ! grep -q registry.example.test "$DOCKER_CONFIG/config.json"; then
    echo "ERROR: failed to authorize: failed to fetch anonymous token: unexpected status from GET" \
      "request to https://registry.example.test/token?service=registry: 403 Forbidden" >&2
    exit 1
  fi
  [[ -f $STUB/digest ]] || { echo "ERROR: $ref: not found" >&2; exit 1; }
  cat "$STUB/digest"
  ;;
"--format {{json .Image}}") cat "$STUB/image.json" ;;
"--raw "*)
  [[ -z ${RAW_DOWN:-} ]] || { echo "ERROR: dial tcp: connection refused" >&2; exit 1; }
  if [[ $ref == *@sha256:eeee* ]]; then cat "$STUB/index.json"; else cat "$STUB/layers.json"; fi
  ;;
*) exit 1 ;;
esac
`

const releaseDockerStub = `#!/usr/bin/env bash
printf 'docker %s\n' "$*" >>"$STUB/calls"
[[ -z ${DOCKER_DOWN:-} ]] || { echo "Cannot connect to the Docker daemon" >&2; exit 125; }
[[ -s $STUB/image_version ]] || exit 1
cat "$STUB/image_version"
`

const (
	verifyTag      = "v2.0.0"
	verifyCommit   = "0123456789012345678901234567890123456789"
	verifyIdentity = "https://github.com/o/r/.github/workflows/ci.yml@refs/tags/"
	verifyImage    = "registry.example.test/permit-mcp"
)

var listedFiles = []string{
	"permit-mcp_2.0.0_darwin_amd64.tar.gz", "permit-mcp_2.0.0_darwin_arm64.tar.gz",
	"permit-mcp_2.0.0_linux_amd64.tar.gz", "permit-mcp_2.0.0_linux_arm64.tar.gz",
	"permit-mcp_2.0.0_windows_amd64.zip", "permit-mcp_2.0.0_windows_arm64.zip",
	"sbom.cdx.json",
}

var hostArchive = "permit-mcp_2.0.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"

func sum(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// archive is a release archive whose program prints printed and records that it ran.
func archive(t *testing.T, name, printed string) string {
	t.Helper()
	program := "#!/bin/sh\n# " + name + "\n[ -z \"$GH_TOKEN$GITHUB_SHA\" ] || echo leaked\n" +
		"echo '" + printed + "'\n"
	return gzipped(t, tarFile{name: "permit-mcp", content: program, mode: 0o755})
}

func gzipped(t *testing.T, file tarFile) string {
	t.Helper()
	var buffer bytes.Buffer
	w := gzip.NewWriter(&buffer)
	if _, err := w.Write([]byte(tarball(t, []tarFile{file}))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

// published is a release as the stand-ins show it. Every part of it is good until changed.
type published struct {
	assets     map[string]string // the files that can be downloaded
	names      []string          // the files that the release lists
	draft      bool
	pre        bool
	changeable bool
	files      map[string]string // files of the stand-ins; "-" leaves one out
}

func checksums(assets map[string]string, names []string) string {
	var list strings.Builder
	for _, name := range names {
		list.WriteString(sum(assets[name]) + "  " + name + "\n")
	}
	return list.String()
}

// sign writes checksums.txt for names, its signature, and the attested hashes.
func (p *published) sign(names []string) {
	p.assets["checksums.txt"] = checksums(p.assets, names)
	p.assets["checksums.txt.sigstore.json"] = sum(p.assets["checksums.txt"])
	var attested strings.Builder
	for _, name := range names {
		attested.WriteString(sum(p.assets[name]) + "\n")
	}
	p.files["attested"] = attested.String()
}

func goodRelease(t *testing.T) *published {
	t.Helper()
	p := &published{assets: map[string]string{}, files: map[string]string{}}
	for _, name := range listedFiles {
		p.assets[name] = archive(t, name, "permit-mcp "+verifyTag)
	}
	p.sign(listedFiles)
	p.names = slices.Sorted(maps.Keys(p.assets))
	digest := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	for _, what := range []string{"blob", "attest", "image"} {
		p.files[what+".identity"] = verifyIdentity + verifyTag
		p.files[what+".issuer"] = "https://token.actions.githubusercontent.com"
		p.files[what+".commit"] = verifyCommit
	}
	manifest := func(os, arch, of string) string {
		return `{"digest":"` + digest(of) + `","platform":{"os":"` + os +
			`","architecture":"` + arch + `"}}`
	}
	attestation := func(of, at string) string {
		return `{"digest":"` + digest(at) + `","platform":{"os":"unknown",` +
			`"architecture":"unknown"},"annotations":{"vnd.docker.reference.type":` +
			`"attestation-manifest","vnd.docker.reference.digest":"` + digest(of) + `"}}`
	}
	p.files["digest"] = digest("e")
	p.files["index.json"] = `{"manifests":[` + manifest("linux", "amd64", "a") + "," +
		manifest("linux", "arm64", "b") + "," + attestation("a", "c") + "," +
		attestation("b", "d") + `]}`
	p.files["layers.json"] = `{"layers":[{"annotations":{"in-toto.io/predicate-type":` +
		`"https://spdx.dev/Document"}},{"annotations":{"in-toto.io/predicate-type":` +
		`"https://slsa.dev/provenance/v1"}}]}`
	p.files["image.json"] = `{"linux/amd64":{"config":{"User":"65532:65532"}},` +
		`"linux/arm64":{"config":{"User":"65532"}}}`
	p.files["image_version"] = "permit-mcp " + verifyTag + "\n"
	return p
}

func (p *published) release(t *testing.T, tag string) string {
	t.Helper()
	assets := []map[string]string{}
	for _, name := range p.names {
		assets = append(assets, map[string]string{"name": name})
	}
	data, err := json.Marshal(map[string]any{
		"tag_name": tag, "draft": p.draft, "prerelease": p.pre, "assets": assets,
		"immutable": !p.changeable,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// verifyPrograms are a checkout and the stand-ins, which show the release in $STUB.
func verifyPrograms(t *testing.T) (repository, stubs) {
	t.Helper()
	r := newRepository(t)
	s := newStubs(t)
	r.write("bin/cosign", releaseCosignStub, 0o700)
	r.write("bin/buildx", releaseBuildxStub, 0o700)
	s.write("curl", releaseCurlStub)
	s.write("gh", releaseGhStub)
	s.write("docker", releaseDockerStub)
	s.write("sleep", sleepStub)
	return r, s
}

// show writes the release for the stand-ins.
func (p *published) show(t *testing.T, tag string, s stubs) {
	t.Helper()
	if _, ok := p.files["release.json"]; !ok {
		p.files["release.json"] = p.release(t, tag)
	}
	for name, content := range p.files {
		if content != "-" {
			s.write(name, content)
		}
	}
	for name, content := range p.assets {
		s.write(filepath.Join("assets", name), content)
	}
}

// verifying puts the stand-ins and the release in place.
func verifying(t *testing.T, p *published) (repository, stubs) {
	t.Helper()
	r, s := verifyPrograms(t)
	p.show(t, verifyTag, s)
	return r, s
}

func verifyEnv(s stubs, extra ...string) []string {
	s.t.Helper()
	return s.env(append([]string{"GITHUB_REPOSITORY=o/r", "GITHUB_SHA=" + verifyCommit},
		extra...)...)
}

const cannotChange = "A published version cannot change"

func TestReleaseVerify(t *testing.T) {
	const other = "https://github.com/o/r/.github/workflows/other.yml@refs/tags/v2.0.0"
	without := func(name string) func(*published) {
		return func(p *published) {
			p.names = slices.DeleteFunc(p.names, func(n string) bool { return n == name })
		}
	}
	file := func(name, content string) func(*published) {
		return func(p *published) { p.files[name] = content }
	}
	replace := func(name, old, content string) func(*published) {
		return func(p *published) {
			p.files[name] = strings.Replace(p.files[name], old, content, 1)
		}
	}
	program := func(file tarFile) func(*published) {
		return func(p *published) {
			p.assets[hostArchive] = gzipped(t, file)
			p.sign(listedFiles)
		}
	}
	tests := []struct {
		name   string
		change func(*published)
		env    []string
		code   int
		want   string
	}{
		{name: "a good release", want: "v2.0.0 is verified"},
		{
			name: "a draft", code: 1, want: "is a draft",
			change: func(p *published) { p.draft = true },
		},
		{
			name: "marked as a pre-release", code: 1, want: "pre-release",
			change: func(p *published) { p.pre = true },
		},
		{
			name: "a file too few", code: 1, want: "nine files",
			change: without("sbom.cdx.json"),
		},
		{
			name: "no signature file", code: 1, want: "nine files",
			change: without("checksums.txt.sigstore.json"),
		},
		{
			name: "a file too many", code: 1, want: "nine files",
			change: func(p *published) { p.names = append(p.names, "extra") },
		},
		{
			name: "no files", code: 1, want: "nine files",
			change: func(p *published) { p.names = nil },
		},
		{
			name: "no release", code: 1, want: "no published release",
			change: file("release.json", "-"),
		},
		{
			name: "an empty answer", code: 2, want: "did not show the release",
			change: file("release.json", ""),
		},
		{
			name: "an empty object", code: 2, want: "did not show the release",
			change: file("release.json", "{}"),
		},
		{
			name: "a network error", code: 2, want: "run the job again",
			env: []string{"NETWORK_DOWN=1"},
		},
		{
			name: "GitHub does not show the release", code: 2, want: "did not show the release",
			env: []string{"GH_DOWN=api"},
		},
		{
			name: "a file that cannot be downloaded", code: 2, want: "could not download",
			change: func(p *published) { delete(p.assets, "sbom.cdx.json") },
		},
		{
			name: "a changed archive", code: 1, want: "does not match",
			change: func(p *published) { p.assets[listedFiles[4]] += "x" },
		},
		{
			name: "a list that leaves a file out", code: 1, want: "does not list",
			change: func(p *published) { p.sign(listedFiles[1:]) },
		},
		{
			name: "an empty list", code: 1, want: "does not list",
			change: func(p *published) { p.sign(nil) },
		},
		{
			name: "a list that was signed before it changed", code: 1,
			want:   "signature of checksums.txt",
			change: func(p *published) { p.assets["checksums.txt.sigstore.json"] = sum("x") },
		},
		{
			name: "signed by another workflow", code: 1, want: "signature of checksums.txt",
			change: file("blob.identity", other),
		},
		{
			name: "signed at another tag", code: 1, want: "signature of checksums.txt",
			change: file("blob.identity", verifyIdentity+"v2.0.1"),
		},
		{
			name: "signed for another commit", code: 1, want: "signature of checksums.txt",
			change: file("blob.commit", strings.Repeat("f", 40)),
		},
		{
			name: "signed by another issuer", code: 1, want: "signature of checksums.txt",
			change: file("blob.issuer", "https://idp.example.test"),
		},
		{
			name: "no trust root", code: 2, want: "could not be checked",
			env: []string{"TUF_DOWN=1"},
		},
		{
			name: "platforms that cannot be read", code: 2, want: "platforms of the image",
			env: []string{"RAW_DOWN=1"},
		},
		{name: "no provenance", code: 1, want: "build provenance", change: file("attested", "")},
		{
			name: "one file without provenance", code: 1, want: "of sbom.cdx.json",
			change: func(p *published) {
				p.files["attested"] = strings.Replace(p.files["attested"],
					sum(p.assets["sbom.cdx.json"]), "", 1)
			},
		},
		{
			name: "provenance of another workflow", code: 1, want: "build provenance",
			change: file("attest.identity", other),
		},
		{
			name: "provenance of another commit", code: 1, want: "build provenance",
			change: file("attest.commit", strings.Repeat("f", 40)),
		},
		{
			name: "GitHub does not answer gh", code: 2, want: "could not be checked",
			env: []string{"GH_DOWN=attestation"},
		},
		{
			name: "a wrong version of the binary", code: 1, want: "version of the binary",
			change: func(p *published) {
				p.assets[hostArchive] = archive(t, hostArchive, "permit-mcp v2.0.1")
				p.sign(listedFiles)
			},
		},
		{
			name: "an archive without the program", code: 1, want: "holds no permit-mcp",
			change: program(tarFile{name: "other", mode: 0o755}),
		},
		{
			name: "a binary that fails", code: 1,
			want: "permit-mcp version failed",
			change: program(
				tarFile{name: "permit-mcp", content: "#!/bin/sh\nexit 3\n", mode: 0o755},
			),
		},
		{
			name: "no image", code: 1, want: "has no image",
			change: file("digest", "-"),
		},
		{
			name: "an empty digest", code: 2, want: "no digest",
			change: file("digest", ""),
		},
		{
			name: "the registry does not answer", code: 2, want: "could not be read",
			env: []string{"REGISTRY_DOWN=1"},
		},
		{
			name: "a private image", code: 2, want: "An admin of the package makes it public",
			env: []string{"PRIVATE=1"},
		},
		{
			name: "an unsigned image", code: 1, want: "signature of the image",
			change: file("unsigned", ""),
		},
		{
			name: "a registry that gives the signature late", want: "v2.0.0 is verified",
			env: []string{"UNANSWERED=4"},
		},
		{
			name: "a release that is not immutable", code: 1, want: "can still be changed",
			change: func(p *published) { p.changeable = true },
		},
		{
			name: "an image of another workflow", code: 1, want: "signature of the image",
			change: file("image.identity", other),
		},
		{
			name: "an image of another tag", code: 1, want: "signature of the image",
			change: file("image.identity", verifyIdentity+"v2.0.1"),
		},
		{
			name: "an image of another commit", code: 1, want: "signature of the image",
			change: file("image.commit", strings.Repeat("f", 40)),
		},
		{
			name: "one architecture", code: 1, want: "SBOM and provenance",
			change: replace("index.json", `"arm64"`, `"s390x"`),
		},
		{
			name: "no attestations", code: 1, want: "SBOM and provenance",
			change: file("layers.json", `{"layers":[]}`),
		},
		{
			name: "an empty index", code: 1, want: "SBOM and provenance",
			change: file("index.json", `{}`),
		},
		{
			name: "root on one platform", code: 1, want: "linux/arm64 runs as",
			change: replace("image.json", `"65532"`, `"0"`),
		},
		{
			name: "no user", code: 1, want: "linux/amd64 runs as",
			change: replace("image.json", `"User":"65532:65532"`, ""),
		},
		{
			name: "no configuration", code: 2, want: "configuration",
			change: file("image.json", "{}"),
		},
		{
			name: "an empty configuration", code: 2, want: "configuration",
			change: file("image.json", ""),
		},
		{
			name: "a wrong version of the image", code: 1, want: "version of the image",
			change: file("image_version", "permit-mcp v2.0.1\n"),
		},
		{
			name: "an image that does not run", code: 1, want: "version failed",
			change: file("image_version", ""),
		},
		{
			name: "no Docker", code: 2, want: "could not run the image",
			env: []string{"DOCKER_DOWN=1"},
		},
	}
	// Shared, as macOS checks each new program when it first runs.
	shared, programs := verifyPrograms(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := goodRelease(t)
			if tt.change != nil {
				tt.change(p)
			}
			release := newStubs(t)
			p.show(t, verifyTag, release)
			r := repository{t: t, dir: shared.dir}
			env := verifyEnv(programs, append([]string{"STUB=" + release.dir}, tt.env...)...)
			got := r.script(env, "release-verify.sh", verifyTag, verifyImage)
			got.want(t, tt.code, tt.want)
			if slices.Contains(tt.env, "UNANSWERED=4") {
				waited(t, release.calls())
			}
			final := tt.code == 1 && !p.changeable
			if said := strings.Contains(got.output, cannotChange); said != final {
				t.Errorf("says that the version cannot change: %v:\n%s", said, got.output)
			}
		})
	}
}

// TestReleaseVerifyImage: that anyone can pull the image, which release-image asks while it is
// signed in and nothing else of the release is there.
func TestReleaseVerifyImage(t *testing.T) {
	for _, tt := range []struct {
		name string
		env  []string
		code int
		want string
	}{
		{name: "public", want: verifyImage + ":v2.0.0 is there for anyone"},
		{
			name: "private", env: []string{"PRIVATE=1"}, code: 2,
			want: "An admin of the package makes it public",
		},
		{name: "missing", code: 2, want: "there is no " + verifyImage + ":v2.0.0"},
		{name: "unreachable", env: []string{"REGISTRY_DOWN=1"}, code: 2, want: "could not be read"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, s := verifyPrograms(t)
			if tt.name != "missing" {
				s.write("digest", "sha256:"+strings.Repeat("e", 64)+"\n")
			}
			signedIn := t.TempDir()
			write(t, filepath.Join(signedIn, "config.json"),
				`{"auths": {"registry.example.test": {}}}`, 0o600)
			env := verifyEnv(s, append([]string{"DOCKER_CONFIG=" + signedIn}, tt.env...)...)
			got := r.script(env, "release-verify.sh", "image", verifyTag, verifyImage)
			got.want(t, tt.code, tt.want)
			if strings.Contains(got.output, cannotChange) {
				t.Errorf("says that a version is published:\n%s", got.output)
			}
			calls := s.calls()
			failed := tt.code != 0
			if failed {
				waited(t, calls)
			}
			for line := range strings.Lines(calls) {
				if !strings.HasPrefix(line, "buildx imagetools inspect ") &&
					(!failed || line != "sleep 5\n") {
					t.Errorf("called: %s", line)
				}
			}
		})
	}
}

// TestReleaseVerifyRunsNothingUnverified: the program runs only once its archive is verified.
func TestReleaseVerifyRunsNothingUnverified(t *testing.T) {
	p := goodRelease(t)
	p.files["attested"] = ""
	r, s := verifying(t, p)
	s.write("tar", "#!/bin/sh\necho \"tar $*\" >>\"$STUB/calls\"\nexit 1\n")
	r.script(verifyEnv(s), "release-verify.sh", verifyTag, verifyImage).want(t, 1, "provenance")
	if calls := s.calls(); strings.Contains(calls, "tar ") {
		t.Errorf("tar ran before the provenance was verified:\n%s", calls)
	}
}

// TestReleaseVerifyGetsItAsAUserWould: the files by https only, without a token
// and with retries, and the image by digest.
func TestReleaseVerifyGetsItAsAUserWould(t *testing.T) {
	r, s := verifying(t, goodRelease(t))
	env := verifyEnv(s, "GH_TOKEN=token_FAKE")
	r.script(env, "release-verify.sh", verifyTag, verifyImage).want(t, 0, "is verified")
	var curls, gh, runs, tags int
	for line := range strings.SplitSeq(s.calls(), "\n") {
		program, _, _ := strings.Cut(line, " ")
		var flags []string
		switch program {
		case "curl":
			curls++
			flags = []string{"--disable ", "--proto =https", "--proto-redir =https", "--retry 5"}
		case "gh":
			gh++
			if strings.HasPrefix(line, "gh api ") {
				continue
			}
			flags = []string{"--source-ref refs/tags/v2.0.0", "--deny-self-hosted-runners"}
		case "docker":
			runs++
			flags = []string{
				"--network none", "--read-only", "--cap-drop=ALL", "no-new-privileges",
				verifyImage + "@sha256:",
			}
		}
		for _, flag := range flags {
			if !strings.Contains(line, flag) {
				t.Errorf("%s without %q: %s", program, flag, line)
			}
		}
		if strings.Contains(line, "token_FAKE") || strings.Contains(line, "Authorization") {
			t.Errorf("a token is on a command line: %s", line)
		}
		if strings.Contains(line, verifyImage+":") {
			tags++
		}
	}
	if curls != 9 || gh != 8 || runs != 1 || tags != 1 {
		t.Errorf("curl %d, gh %d, docker %d, by tag %d times:\n%s", curls, gh, runs, tags,
			s.calls())
	}
}

func TestReleaseVerifyOfAPreRelease(t *testing.T) {
	const tag = "v2.0.0-rc.1"
	r, s := verifyPrograms(t)
	for _, pre := range []bool{true, false} {
		p := goodRelease(t)
		p.pre = pre
		rename := func(name string) string {
			return strings.Replace(name, "2.0.0", "2.0.0-rc.1", 1)
		}
		assets, names := map[string]string{}, []string{}
		for _, name := range listedFiles {
			names = append(names, rename(name))
			assets[rename(name)] = archive(t, name, "permit-mcp "+tag)
		}
		p.assets = assets
		p.sign(names)
		p.names = slices.Sorted(maps.Keys(p.assets))
		for _, what := range []string{"blob", "attest", "image"} {
			p.files[what+".identity"] = verifyIdentity + tag
		}
		p.files["image_version"] = "permit-mcp " + tag + "\n"
		p.show(t, tag, s)
		got := r.script(verifyEnv(s), "release-verify.sh", tag, verifyImage)
		if pre {
			got.want(t, 0, "is verified")
		} else {
			got.want(t, 1, "pre-release")
		}
	}
}

func TestReleaseVerifyNeedsItsInputsAndTools(t *testing.T) {
	r, s := verifying(t, goodRelease(t))
	env := verifyEnv(s)
	r.script(env, "release-verify.sh", verifyTag).want(t, 2, "usage")
	r.script(env, "release-verify.sh", "v1.0.0", verifyImage).want(t, 1, "not a version of 2.x")
	r.script(env, "release-verify.sh", verifyTag, "").want(t, 2, "image repository")
	r.script(env, "release-verify.sh", "image", verifyTag).want(t, 1, "not a version of 2.x")
	r.script(env, "release-verify.sh", "image", verifyTag, "").want(t, 2, "image repository")
	r.script(s.env(), "release-verify.sh", verifyTag, verifyImage).want(t, 2, "GITHUB_")
	if calls := s.calls(); calls != "" {
		t.Errorf("something was called:\n%s", calls)
	}
	for _, tool := range []string{"cosign", "buildx"} {
		r, s := verifying(t, goodRelease(t))
		if err := os.Remove(filepath.Join(r.dir, "bin", tool)); err != nil {
			t.Fatal(err)
		}
		r.script(verifyEnv(s), "release-verify.sh", verifyTag, verifyImage).
			want(t, 2, "fetch-tool.sh "+tool)
	}
}

// TestReleaseVerifyHashes: with sha256sum alone, with shasum alone and with neither. The PATH
// holds what the script needs and nothing else, which also shows that a missing tool fails.
func TestReleaseVerifyHashes(t *testing.T) {
	needed := []string{
		"bash", "env", "cat", "cp", "cut", "dirname", "grep", "gzip", "jq", "mkdir", "mktemp",
		"od", "rm", "sort", "tar", "tr", "uname", "curl", "gh", "sleep",
	}
	r, s := verifying(t, goodRelease(t))
	find := func(tool string) (string, error) {
		if path := filepath.Join(s.dir, tool); exists(path) {
			return path, nil
		}
		return exec.LookPath(tool)
	}
	// Where there is no sha256sum, one that calls shasum, a Perl program that needs no other name
	// in the PATH.
	if _, err := exec.LookPath("sha256sum"); err != nil {
		shasum, err := exec.LookPath("shasum")
		if err != nil {
			t.Fatal(err)
		}
		s.write("sha256sum", "#!/bin/sh\nexec "+shasum+" -a 256 \"$@\"\n")
	}
	for _, tt := range []struct {
		name  string
		tools []string
		code  int
		want  string
	}{
		{"shasum", []string{"docker", "shasum"}, 0, "is verified"},
		{"sha256sum", []string{"docker", "sha256sum"}, 0, "is verified"},
		{"no Docker", []string{"shasum"}, 2, "docker is missing"},
		{"neither", []string{"docker"}, 2, "shasum"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bin := t.TempDir()
			for _, tool := range slices.Concat(needed, tt.tools) {
				found, err := find(tool)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(found, filepath.Join(bin, tool)); err != nil {
					t.Fatal(err)
				}
			}
			r.script(verifyEnv(s, "PATH="+bin), "release-verify.sh", verifyTag, verifyImage).
				want(t, tt.code, tt.want)
		})
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
