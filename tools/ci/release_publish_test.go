package ci

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// releasesStub stands in for gh and GitHub's releases. The file releases holds the releases that
// GitHub has, and assets/<id> the files of one.
const releasesStub = `#!/usr/bin/env bash
printf 'gh %s\n' "$*" >>"$STUB/calls"
[[ $* != *"${GH_FAILS:-no call}"* ]] || { echo "gh: ::error::planted (HTTP 500)" >&2; exit 1; }
release() {
  local names='' file
  for file in "$STUB/assets/$1"/*; do
    [[ -f $file ]] || continue
    names+=",{\"name\":\"${file##*/}\",\"state\":\"uploaded\",\"digest\":\"sha256:$(
      { sha256sum "$file" 2>/dev/null || shasum -a 256 "$file"; } | cut -d' ' -f1)\"}"
  done
  jq -c --argjson assets "[${names#,}]" '. + {assets: $assets}' "$STUB/release-$1"
}
case "$*" in
*commits/tags/*) cat "$STUB/commit" ;;
*releases\?per_page*)
  for each in "$STUB"/release-*; do [[ ! -f $each ]] || release "${each##*-}"; done | jq -s . ;;
*"-X POST"*)
  mkdir -p "$STUB/assets/7"
  jq -n '{id: 7, draft: true, tag_name: "'"$TAG"'"}' >"$STUB/release-7"
  release 7
  ;;
*"-X PATCH"*) cat "$STUB/release-7" | jq '.draft = false' ;;
"release upload "*)
  [[ $4 == --clobber && $5 == --repo && $6 == o/r && $7 == -- ]] || exit 1
  shift 7
  for file in "$@"; do
    [[ -f $file ]] || { echo "no file $file" >&2; exit 1; }
    [[ ${file##*/} == "${LOST:-}" ]] || cp "$file" "$STUB/assets/7/"
  done
  [[ -z ${BROKEN:-} ]] || echo x >>"$STUB/assets/7/$BROKEN"
  ;;
*releases/7) release 7 ;;
*) echo "no answer for $*" >&2; exit 1 ;;
esac
`

// blobStub stands in for cosign. It makes a bundle, and verifies it for the identity in $IDENTITY.
const blobStub = `#!/usr/bin/env bash
printf 'cosign %s\n' "$*" >>"$STUB/calls"
[[ -z ${SIGN_FAILS:-} || $1 != sign-blob ]] || exit 1
bundle='' identity='' sha=''
for ((i = 1; i <= $#; i++)); do
  next=$((i + 1))
  case ${!i} in
  --bundle) bundle=${!next} ;;
  --certificate-identity) identity=${!next} ;;
  --certificate-github-workflow-sha) sha=${!next} ;;
  esac
done
case $1 in
sign-blob) echo '{}' >"$bundle" ;;
verify-blob) [[ -f $bundle && $identity == "$IDENTITY" && $sha == "$GITHUB_SHA" ]] ;;
esac
`

const releaseSHA = "cccccccccccccccccccccccccccccccccccccccc"

type releasing struct {
	repository
	stubs
	programs releasePrograms
	tag      string
	// The hash of checksums.txt that release-build.sh reported.
	built string
}

// releasePrograms are a checkout with its scripts and the stand-ins. The cases of a test share
// them, as macOS checks each new program when it first runs, which takes half a second.
type releasePrograms struct {
	checkout repository
	stubs    stubs
}

func newReleasePrograms(t *testing.T) releasePrograms {
	t.Helper()
	p := releasePrograms{newRepository(t), newStubs(t)}
	p.checkout.write("bin/cosign", blobStub, 0o700)
	p.stubs.write("gh", releasesStub)
	return p
}

// newReleasing is a folder with the files that release-build.sh made in dist.
func newReleasing(t *testing.T, programs releasePrograms, tag string) releasing {
	t.Helper()
	r := releasing{repository{t: t, dir: t.TempDir()}, newStubs(t), programs, tag, ""}
	r.stubs.write("commit", `{"sha":"`+releaseSHA+`"}`)
	var sums strings.Builder
	for _, name := range releaseFiles(strings.TrimPrefix(tag, "v")) {
		r.repository.write("dist/"+name, "the file "+name, 0o600)
		sum := sha256.Sum256([]byte("the file " + name))
		sums.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	r.repository.write("dist/checksums.txt", sums.String(), 0o600)
	r.built = hashOf(sums.String())
	return r
}

func (r releasing) release(command string, env ...string) result {
	r.repository.t.Helper()
	env = r.programs.stubs.env(append([]string{
		"STUB=" + r.stubs.dir,
		"GITHUB_ACTIONS=true", "GITHUB_REPOSITORY=o/r", "GITHUB_SHA=" + releaseSHA, "TAG=" + r.tag,
		"ACTIONS_ID_TOKEN_REQUEST_URL=https://token.example.test",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN=FAKE", "GH_TOKEN=FAKE", "BUILT_CHECKSUMS=" + r.built,
		"IDENTITY=https://github.com/o/r/.github/workflows/ci.yml@refs/tags/" + r.tag,
	}, env...)...)
	script := filepath.Join(r.programs.checkout.dir, ".github", "scripts", "release-publish.sh")
	return run(r.repository.t, r.repository.dir, env, script, command, r.tag, "dist")
}

// existing puts a release on GitHub, with the files of dist and those of more.
func (r releasing) existing(id int, draft bool, more map[string]string) {
	r.repository.t.Helper()
	number := strconv.Itoa(id)
	r.stubs.write("release-"+number, `{"id":`+number+`,"draft":`+strconv.FormatBool(draft)+
		`,"tag_name":"`+r.tag+`"}`)
	files, err := filepath.Glob(filepath.Join(r.repository.dir, "dist", "*"))
	if err != nil {
		r.repository.t.Fatal(err)
	}
	for _, file := range files {
		r.stubs.write("assets/"+number+"/"+filepath.Base(file), read(r.repository.t, file))
	}
	for name, content := range more {
		r.stubs.write("assets/"+number+"/"+name, content)
	}
}

func TestReleaseSign(t *testing.T) {
	programs := newReleasePrograms(t)
	t.Run("in a job with an identity", func(t *testing.T) {
		r := newReleasing(t, programs, "v2.0.0")
		r.release("sign").want(t, 0, "is signed")
		inOrder(t, r.calls(), "cosign sign-blob --yes --oidc-provider github-actions --bundle ",
			"cosign verify-blob --bundle ",
			"--certificate-oidc-issuer https://token.actions.githubusercontent.com")
		if _, err := os.Stat(filepath.Join(r.repository.dir, "dist",
			"checksums.txt.sigstore.json")); err != nil {
			t.Error(err)
		}
	})
	for name, tt := range map[string]struct {
		env  string
		code int
		want string
	}{
		"on a laptop":      {"GITHUB_ACTIONS=", 2, "only in a GitHub Actions job"},
		"without id-token": {"ACTIONS_ID_TOKEN_REQUEST_URL=", 2, "only in a GitHub Actions job"},
		"signing fails":    {"SIGN_FAILS=1", 2, "signing"},
		"another identity": {"IDENTITY=other", 1, "does not verify"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleasing(t, programs, "v2.0.0")
			r.release("sign", tt.env).want(t, tt.code, tt.want)
			if tt.code == 2 && tt.want != "signing" && r.calls() != "" {
				t.Errorf("cosign was called:\n%s", r.calls())
			}
		})
	}
}

// TestReleaseFiles: only the files that the checksums cover are signed and published.
func TestReleaseFiles(t *testing.T) {
	programs := newReleasePrograms(t)
	const archive = "dist/permit-mcp_2.0.0_linux_amd64.tar.gz"
	for name, change := range map[string]func(releasing) error{
		"a file too many": func(r releasing) error {
			r.repository.write("dist/more.txt", "more", 0o600)
			return nil
		},
		"a hidden file": func(r releasing) error {
			r.repository.write("dist/.more", "more", 0o600)
			return nil
		},
		"a file too few": func(r releasing) error {
			return os.Remove(filepath.Join(r.repository.dir, archive))
		},
		"a changed file": func(r releasing) error {
			r.repository.write(archive, "changed", 0o600)
			return nil
		},
		"a file without a checksum": func(r releasing) error {
			path := filepath.Join(r.repository.dir, "dist", "checksums.txt")
			_, rest, _ := strings.Cut(read(r.repository.t, path), "\n")
			r.repository.write("dist/checksums.txt", rest, 0o600)
			return nil
		},
		"a folder in place of a file": func(r releasing) error {
			path := filepath.Join(r.repository.dir, "dist", "checksums.txt")
			lines := strings.SplitAfter(read(r.repository.t, path), "\n")
			lines = slices.DeleteFunc(lines, func(line string) bool {
				return strings.HasSuffix(line, filepath.Base(archive)+"\n")
			})
			r.repository.write("dist/checksums.txt", strings.Join(lines, ""), 0o600)
			if err := os.Remove(filepath.Join(r.repository.dir, archive)); err != nil {
				return err
			}
			return os.Mkdir(filepath.Join(r.repository.dir, archive), 0o700)
		},
		"no checksums": func(r releasing) error {
			r.repository.write("dist/checksums.txt", "", 0o600)
			return nil
		},
	} {
		for _, command := range []string{"sign", "publish"} {
			t.Run(name+", "+command, func(t *testing.T) {
				t.Parallel()
				r := newReleasing(t, programs, "v2.0.0")
				if command == "publish" {
					r.repository.write("dist/checksums.txt.sigstore.json", "{}", 0o600)
				}
				if err := change(r); err != nil {
					t.Fatal(err)
				}
				code, want := 1, "files of the release"
				if strings.HasPrefix(name, "a folder") {
					code, want = 2, "hashing the files failed"
				}
				r.release(command).want(t, code, want)
				if r.calls() != "" {
					t.Errorf("the files were used:\n%s", r.calls())
				}
			})
		}
	}
}

// TestReleaseOfAnotherBuild: the artifact of a run can be replaced by any job of the run, and then
// its files agree with each other. The hash from the output of release-build tells them apart.
func TestReleaseOfAnotherBuild(t *testing.T) {
	programs := newReleasePrograms(t)
	for name, built := range map[string]string{
		"other files": hashOf("the checksums of the build"), "no hash": "",
	} {
		for _, command := range []string{"sign", "publish"} {
			t.Run(name+", "+command, func(t *testing.T) {
				r := newReleasing(t, programs, "v2.0.0")
				if command == "publish" {
					r.repository.write("dist/checksums.txt.sigstore.json", "{}", 0o600)
				}
				r.built = built
				r.release(command).want(t, 1, "not the files that release-build made")
				if r.calls() != "" {
					t.Errorf("the files were used:\n%s", r.calls())
				}
			})
		}
	}
}

// TestReleaseLatest: a patch of an older version can be published after a newer version.
func TestReleaseLatest(t *testing.T) {
	programs := newReleasePrograms(t)
	for name, tt := range map[string]struct{ release, latest string }{
		"a higher version is public": {
			`"tag_name":"v2.10.0","draft":false,"prerelease":false`, "false",
		},
		"a lower version is public": {
			`"tag_name":"v2.8.10","draft":false,"prerelease":false`, "true",
		},
		"a higher version is a draft": {
			`"tag_name":"v2.10.0","draft":true,"prerelease":false`, "true",
		},
		"a higher pre-release is public": {
			`"tag_name":"v2.10.0-rc.1","draft":false,"prerelease":true`, "true",
		},
		"only 1.x is public": {`"tag_name":"v1.99.0","draft":false,"prerelease":false`, "true"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleasing(t, programs, "v2.9.1")
			r.repository.write("dist/checksums.txt.sigstore.json", "{}", 0o600)
			r.stubs.write("release-9", `{"id":9,`+tt.release+`}`)
			r.release("publish").want(t, 0, "Published v2.9.1")
			if calls := r.calls(); !strings.HasSuffix(calls, "make_latest="+tt.latest+"\n") {
				t.Errorf("want make_latest=%s:\n%s", tt.latest, calls)
			}
		})
	}
}

func TestReleasePublish(t *testing.T) {
	programs := newReleasePrograms(t)
	const patch = "gh api -X PATCH repos/o/r/releases/7 "
	signed := func(t *testing.T, tag string) releasing {
		t.Helper()
		r := newReleasing(t, programs, tag)
		r.repository.write("dist/checksums.txt.sigstore.json", "{}", 0o600)
		return r
	}
	for tag, flags := range map[string]string{
		"v2.0.0":      "-F draft=false -F prerelease=false -f make_latest=true",
		"v2.1.0-rc.1": "-F draft=false -F prerelease=true -f make_latest=false",
	} {
		t.Run(tag, func(t *testing.T) {
			r := signed(t, tag)
			r.release("publish").want(t, 0, "Published "+tag)
			calls := r.calls()
			inOrder(t, calls, "gh api repos/o/r/commits/tags/"+tag, "releases?per_page",
				"gh api -X POST repos/o/r/releases ", "gh release upload "+tag+" ",
				"gh api repos/o/r/releases/7\n", patch+flags)
			if !strings.Contains(calls, "-F draft=true") {
				t.Errorf("the release is not made as a draft:\n%s", calls)
			}
			if !strings.HasSuffix(calls, flags+"\n") {
				t.Errorf("publishing is not the last call:\n%s", calls)
			}
		})
	}

	tests := []struct {
		name  string
		setUp func(releasing)
		env   []string
		code  int
		want  string
		// Whether a call may change GitHub, and whether the draft is published.
		writes, published bool
	}{
		{
			name: "a draft of a run that failed",
			setUp: func(r releasing) {
				r.existing(7, true, map[string]string{"sbom.cdx.json": "old"})
			},
			want:      "Published v2.0.0",
			writes:    true,
			published: true,
		},
		{
			name: "a draft with a file of someone else",
			setUp: func(r releasing) {
				r.existing(7, true, map[string]string{"more.txt": "more"})
			},
			code: 1, want: "does not hold the files", writes: true,
		},
		{
			name: "two drafts",
			setUp: func(r releasing) {
				r.existing(7, true, nil)
				r.existing(8, true, nil)
			},
			code: 1, want: "more than one release",
		},
		{
			name: "public already",
			want: "is public already",
			setUp: func(r releasing) {
				r.existing(8, false, map[string]string{"sbom.cdx.json": "2"})
			},
		},
		{
			name: "public with another archive",
			setUp: func(r releasing) {
				r.existing(8, false, map[string]string{
					"permit-mcp_2.0.0_linux_amd64.tar.gz": "other",
				})
			},
			code: 1, want: "release the next patch version",
		},
		{
			name: "public with a file too many",
			setUp: func(r releasing) {
				r.existing(8, false, map[string]string{"more.txt": "more"})
			},
			code: 1,
			want: "release the next patch version",
		},
		{
			name: "a tag that moved", code: 1, want: "no longer names the commit",
			setUp: func(r releasing) { r.stubs.write("commit", `{"sha":"other"}`) },
		},
		{
			name: "a file that did not arrive", env: []string{"LOST=sbom.cdx.json"},
			code: 1, want: "does not hold the files", writes: true,
		},
		{
			name: "a file that arrived broken", env: []string{"BROKEN=sbom.cdx.json"},
			code: 1, want: "does not hold the files", writes: true,
		},
		{
			name: "GitHub does not list the releases", env: []string{"GH_FAILS=per_page"},
			code: 2, want: "::error::planted",
		},
		{
			name: "publishing fails", env: []string{"GH_FAILS=PATCH"}, code: 2,
			want: "Run the failed jobs again", writes: true, published: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := signed(t, "v2.0.0")
			if tt.setUp != nil {
				tt.setUp(r)
			}
			got := r.release("publish", tt.env...)
			got.want(t, tt.code, tt.want)
			calls := r.calls()
			if strings.Contains(calls, patch) != tt.published {
				t.Errorf("published: want %t:\n%s", tt.published, calls)
			}
			if !tt.writes && (strings.Contains(calls, "-X") || strings.Contains(calls, "upload")) {
				t.Errorf("GitHub was changed:\n%s", calls)
			}
			if strings.Contains(calls, "DELETE") || strings.Contains(calls, "release delete") {
				t.Errorf("something was deleted:\n%s", calls)
			}
			if strings.Contains(unguarded(got.output), "planted") {
				t.Errorf("what GitHub answered can run workflow commands:\n%s", got.output)
			}
		})
	}
}
