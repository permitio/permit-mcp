package ci

import (
	"path/filepath"
	"strings"
	"testing"
)

// environmentStub stands in for gh. It answers for the environment release from a file, and as
// GitHub does for one that does not exist without it.
const environmentStub = `#!/usr/bin/env bash
printf 'gh %s\n' "$*" >>"$STUB/calls"
[[ -z ${GH_DOWN:-} ]] || { echo "error connecting to api.example.test" >&2; exit 1; }
if [[ ! -f $STUB/environment ]]; then
  echo '{"message":"Not Found","status":"404"}'
  echo "gh: Not Found (HTTP 404)" >&2
  exit 1
fi
cat "$STUB/environment"
`

const reviewed = `{"name":"release","can_admins_bypass":false,"protection_rules":[` +
	`{"type":"required_reviewers","prevent_self_review":true,"reviewers":[{"type":"Team"}]},` +
	`{"type":"branch_policy"}]}`

// releaseCheck runs release-check.sh in the checkout of a tag. The commit of the tag is on main,
// unless it is offMain: then it comes after the one on main, which has the tag v2.0.2.
func releaseCheck(
	t *testing.T, programs releasePrograms, tag, environment string, offMain bool, env ...string,
) (result, string) {
	t.Helper()
	r := repository{t: t, dir: t.TempDir()}
	r.git("init", "--quiet", "--initial-branch=trunk")
	r.commit()
	r.git("update-ref", "refs/remotes/origin/main", "HEAD")
	if offMain {
		r.git("tag", "v2.0.2")
		r.commit()
	}
	r.git("tag", tag)
	s := newStubs(t)
	if environment != "" {
		s.write("environment", environment)
	}
	env = programs.stubs.env(append([]string{
		"STUB=" + s.dir,
		"GITHUB_REF=refs/tags/" + tag, "GITHUB_REPOSITORY=o/r",
		"IMAGE_REPOSITORY=ghcr.io/o/permit-mcp",
	}, env...)...)
	script := filepath.Join(programs.checkout.dir, ".github", "scripts", "release-check.sh")
	return run(t, r.dir, env, script), s.calls()
}

func TestReleaseCheck(t *testing.T) {
	programs := newReleasePrograms(t)
	programs.stubs.write("gh", environmentStub)
	noRules := `{"name":"release","can_admins_bypass":false,"protection_rules":[]}`
	tests := []struct {
		name, tag, environment string
		offMain                bool
		env                    []string
		code                   int
		want                   string
	}{
		{name: "a release", tag: "v2.0.0", environment: reviewed, want: "v2.0.0 may be released"},
		{name: "a pre-release", tag: "v2.1.0-rc.1", environment: reviewed, want: "may be released"},
		{
			name: "a commit that is not on main", tag: "v2.0.0", environment: reviewed,
			offMain: true, code: 1, want: "not on main",
		},
		{
			name: "no image repository", tag: "v2.0.0", environment: reviewed,
			env: []string{"IMAGE_REPOSITORY="}, code: 1, want: "IMAGE_REPOSITORY in ci.yml",
		},
		{
			name: "an image repository with a tag", tag: "v2.0.0", environment: reviewed,
			env:  []string{"IMAGE_REPOSITORY=ghcr.io/o/permit-mcp:latest"},
			code: 1, want: "IMAGE_REPOSITORY in ci.yml",
		},
		{
			name: "a registry without a login", tag: "v2.0.0", environment: reviewed,
			env:  []string{"IMAGE_REPOSITORY=registry.example.test/o/permit-mcp"},
			code: 1, want: "IMAGE_REPOSITORY in ci.yml",
		},
		{
			name: "a host that starts like GitHub's registry", tag: "v2.0.0", environment: reviewed,
			env:  []string{"IMAGE_REPOSITORY=ghcr.io.example.test/o/permit-mcp"},
			code: 1, want: "IMAGE_REPOSITORY in ci.yml",
		},
		{
			name: "an image without an owner", tag: "v2.0.0", environment: reviewed,
			env:  []string{"IMAGE_REPOSITORY=ghcr.io/permit-mcp"},
			code: 1, want: "IMAGE_REPOSITORY in ci.yml",
		},
		{name: "no environment", tag: "v2.0.0", code: 1, want: "no environment release"},
		{
			name: "an environment without rules", tag: "v2.0.0", environment: noRules,
			code: 1, want: "asks no reviewer",
		},
		{
			name: "a rule without reviewers", tag: "v2.0.0", code: 1, want: "asks no reviewer",
			environment: strings.Replace(reviewed, `[{"type":"Team"}]`, "[]", 1),
		},
		{
			name: "a reviewer may approve what they tagged", tag: "v2.0.0", code: 1,
			want: "Prevent self-review",
			environment: strings.Replace(reviewed, `"prevent_self_review":true`,
				`"prevent_self_review":false`, 1),
		},
		{
			name: "admins may bypass the reviewers", tag: "v2.0.0", code: 1, want: "bypass",
			environment: strings.Replace(reviewed, "false", "true", 1),
		},
		{
			name: "GitHub does not say whether admins may", tag: "v2.0.0", code: 2,
			want:        "could not run",
			environment: strings.Replace(reviewed, `"can_admins_bypass":false,`, "", 1),
		},
		{
			name: "GitHub does not answer", tag: "v2.0.0", environment: reviewed,
			env: []string{"GH_DOWN=1"}, code: 2, want: "could not run",
		},
		{
			name: "an answer that is no environment", tag: "v2.0.0", environment: "[]",
			code: 2, want: "could not run",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := releaseCheck(t, programs, tt.tag, tt.environment, tt.offMain, tt.env...)
			got.want(t, tt.code, tt.want)
			if passed := strings.Contains(got.output, "may be released"); passed != (tt.code == 0) {
				t.Errorf("exit code %d with the output:\n%s", got.code, got.output)
			}
		})
	}
}

// TestReleaseTags keeps which tags are a release: the file names and the version of the server hold
// the tag, and the go command stamps only a semantic version.
func TestReleaseTags(t *testing.T) {
	r := newRepository(t)
	for tag, version := range map[string]string{
		"v2.0.0": "2.0.0", "v2.10.3": "2.10.3", "v2.0.0-rc.1": "2.0.0-rc.1",
		"v2.0.0-0a.b-c": "2.0.0-0a.b-c",
		"v2.0":          "", "v2.0.0.1": "", "v2.00.0": "", "v2.0.01": "", "v2.0.0-": "",
		"v2.0.0-rc.01": "", "v2.0.0-rc..1": "", "v2.0.0+build": "", "v1.2.3": "", "v20.0.0": "",
		"2.0.0": "", "v2.x.0": "", "v2.0.0-$(id)": "", "v2.0.0-a/b": "",
		"v2.0.0-a\nv2.0.0": "", "": "",
	} {
		got := r.script(nil, "release-check.sh", "version", tag)
		if version != "" {
			got.want(t, 0, "")
			if got.output != version+"\n" {
				t.Errorf("the version of %q is %q, want %q", tag, got.output, version)
			}
			continue
		}
		got.want(t, 1, "is not a version of 2.x")
	}
}

// TestReleaseCheckNeedsATag: the ref of a branch, and a tag that is not the commit checked out.
func TestReleaseCheckNeedsATag(t *testing.T) {
	programs := newReleasePrograms(t)
	programs.stubs.write("gh", environmentStub)
	got, calls := releaseCheck(t, programs, "v2.0.0", reviewed, false, "GITHUB_REF=refs/heads/main")
	got.want(t, 1, "is not a version of 2.x")
	if calls != "" {
		t.Errorf("GitHub was asked:\n%s", calls)
	}
	got, _ = releaseCheck(t, programs, "v2.0.0", reviewed, false, "GITHUB_REF=refs/tags/v2.0.1")
	got.want(t, 2, "there is no tag v2.0.1")
	got, _ = releaseCheck(t, programs, "v2.0.0", reviewed, true, "GITHUB_REF=refs/tags/v2.0.2")
	got.want(t, 2, "the checkout is not the commit of v2.0.2")
}
