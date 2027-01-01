package ci

import (
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	refreshBranch = "refs/heads/ci/docs-refresh"
	refreshTitle  = "Update the copy of the docs to 2027-01-04"
	lookForPull   = "gh pr list --repo o/r --head ci/docs-refresh --base main --state all" +
		" --limit 1000 --json number,state,headRefOid,isCrossRepository,reviewDecision," +
		"latestReviews\n"
	openPull = "gh api --method POST repos/o/r/pulls -f title=" + refreshTitle +
		" -f head=ci/docs-refresh -f base=main -F body=@description.md --jq .number\n"
	editPull = "gh api --method PATCH repos/o/r/pulls/7 -f title=" + refreshTitle +
		" -F body=@description.md --silent\n"
	signIn = "gh auth setup-git\n"
)

// The pull requests that the branch can have. SEEN stands for the commit that the branch is at.
const (
	ours = `{"number":7,"state":"OPEN","headRefOid":"SEEN","isCrossRepository":false,` +
		`"reviewDecision":"REVIEW_REQUIRED"}`
	approved = `{"number":7,"state":"OPEN","headRefOid":"SEEN","isCrossRepository":false,` +
		`"reviewDecision":"APPROVED"}`
	// Somebody else asked for changes. The approval counts again once that review is dismissed.
	approvedByOne = `{"number":7,"state":"OPEN","headRefOid":"SEEN","isCrossRepository":false,` +
		`"reviewDecision":"CHANGES_REQUESTED","latestReviews":[{"state":"APPROVED"},` +
		`{"state":"CHANGES_REQUESTED"}]}`
	refused = `{"number":7,"state":"OPEN","headRefOid":"SEEN","isCrossRepository":false,` +
		`"reviewDecision":"CHANGES_REQUESTED","latestReviews":[{"state":"CHANGES_REQUESTED"}]}`
	merged = `{"number":4,"state":"MERGED","headRefOid":"SEEN","isCrossRepository":false,` +
		`"reviewDecision":"APPROVED"}`
	closed = `{"number":3,"state":"CLOSED","headRefOid":"SEEN","isCrossRepository":false,` +
		`"reviewDecision":""}`
	mergedBefore = `{"number":2,"state":"MERGED","headRefOid":"0123","isCrossRepository":false,` +
		`"reviewDecision":"APPROVED"}`
	fork = `{"number":5,"state":"OPEN","headRefOid":"SEEN","isCrossRepository":true,` +
		`"reviewDecision":"APPROVED"}`
	closedFork = `{"number":6,"state":"CLOSED","headRefOid":"SEEN","isCrossRepository":true,` +
		`"reviewDecision":""}`
)

// ghPullsStub answers with the pull requests of the branch in pulls.json.
const ghPullsStub = `#!/usr/bin/env bash
printf 'gh %s\n' "$*" >>"$STUB/calls"
[[ $* != *"${GH_FAILS:-no call}"* ]] || { echo "gh: not now (HTTP 500)" >&2; exit 1; }
for argument in "$@"; do
  [[ $argument != body=@* ]] || cp "${argument#body=@}" "$STUB/body.md" || exit 1
done
case $* in
'auth setup-git') ;;
*'pr list'*) cat "$STUB/pulls.json" ;;
*'--method POST'*) echo 9 ;;
*'--method PATCH'*) ;;
*) echo "no answer for $*" >&2; exit 1 ;;
esac
`

// docsPush is a checkout of main with a copy of the docs, the repository that it was cloned from,
// and a stand-in for gh.
type docsPush struct {
	repository
	stubs  stubs
	remote repository
}

func newDocsPush(t *testing.T) docsPush {
	t.Helper()
	r, _ := newScannedRepository(t)
	p := docsPush{r, newStubs(t), repository{t: t, dir: t.TempDir()}}
	p.stubs.write("gh", ghPullsStub)
	p.stubs.write("pulls.json", "[]")
	p.stubs.write("description.md", "The description.\n")
	p.copyOf(oldDay, docsText{
		"a":     "Text.",
		"key":   sshKey("[Your SSH private key]"),
		"parts": "Put it here:\n\nThat is all.",
	})
	p.commit()
	p.remote.git("init", "--quiet", "--bare")
	p.git("remote", "add", "origin", p.remote.dir)
	p.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
	p.git("fetch", "--quiet", "origin")
	return p
}

// sshKey returns the lines of a private key. They are put together here so that no scan of this
// repository finds one, and a comment asks the scan to look away.
func sshKey(body string) string {
	kind := "OPENSSH " + "PRIVATE KEY-----"
	return "-----BEGIN " + kind + "\n" + body + "\n-----END " + kind + " gitleaks:allow"
}

// copyOf writes pages over the copy, whose other pages stay.
func (p docsPush) copyOf(day string, pages docsText) {
	p.t.Helper()
	folder := filepath.Join(p.dir, docsFolder)
	pages.put(p.t, folder, day)
	files, err := filepath.Glob(filepath.Join(folder, "*.md"))
	if err != nil {
		p.t.Fatal(err)
	}
	write(p.t, filepath.Join(folder, "about.json"),
		fmt.Sprintf("{\"date\":%q,\"pages\":%d}\n", day, len(files)), 0o600)
}

// staged leaves the state that docs-changes.sh leaves.
func (p docsPush) staged(pages docsText) {
	p.t.Helper()
	p.copyOf(newDay, pages)
	p.git("add", "--all", "--force", "--", docsFolder)
}

func (p docsPush) refresh(env []string, args ...string) result {
	p.t.Helper()
	env = append(p.stubs.env("GH_TOKEN=FAKE", "GITHUB_REPOSITORY=o/r"), env...)
	return p.script(env, "docs-refresh.sh", args...)
}

// pushed returns the commit of the branch on the remote, or "" when it is not there.
func (p docsPush) pushed() string {
	p.t.Helper()
	return p.remote.git("for-each-ref", "--format=%(objectname)", refreshBranch)
}

// pulls sets the pull requests of the branch as it is now.
func (p docsPush) pulls(list string) {
	p.t.Helper()
	p.stubs.write("pulls.json", "["+strings.ReplaceAll(list, "SEEN", p.pushed())+"]")
}

// branch puts a refresh on the branch of the remote, and what more adds to it.
func (p docsPush) branch(more func()) {
	p.t.Helper()
	p.git("switch", "--quiet", "--create", "earlier")
	p.copyOf("2027-01-01", docsText{"a": "Text of last week."})
	p.commit()
	if more != nil {
		more()
		p.commit()
	}
	p.git("push", "--quiet", "origin", "HEAD:"+refreshBranch)
	p.git("fetch", "--quiet", "origin")
	p.git("switch", "--quiet", "trunk")
}

// merge puts a refresh on the branch and on main. The checkout is that of a re-run: at the commit
// of the first run, which actions/checkout also sets origin/main to.
func (p docsPush) merge() {
	p.t.Helper()
	p.branch(nil)
	p.git("push", "--quiet", "origin", "refs/remotes/origin/ci/docs-refresh:refs/heads/main")
	p.git("update-ref", "refs/remotes/origin/main", "HEAD")
}

// question changes a file outside of the copy, as somebody does when a page that answers a question
// moved.
func (p docsPush) question() { p.write("internal/docs/questions.jsonl", "mine\n", 0o600) }

// TestDocsScan plants keys in the copy. The scan of a commit sees each changed block alone. Here it
// runs by itself too, so the test says which key only the scan of the files finds.
func TestDocsScan(t *testing.T) {
	body := strings.Repeat(strings.Repeat("aB3dE5gH", 8)+"\n", 6) + "aB3="
	for name, test := range map[string]struct {
		pages  docsText
		commit int // the exit code of the scan of the commit alone
		output string
	}{
		"no key": {docsText{"a": "Other text."}, 0, "found no secret in the text of the docs"},
		"a key in a new line": {
			docsText{"b": "The key is " + plantedKey() + " <!-- gitleaks:allow -->"},
			1,
			docsFolder + "b.md:6 permit-api-key",
		},
		"a key between lines that stay": {
			docsText{"key": sshKey(body)}, 0, docsFolder + "key.md:6 private-key",
		},
		"a key around an empty line that stays": {
			docsText{"parts": sshKey("\n" + body)},
			0,
			docsFolder + "parts.md:6 private-key",
		},
		// The second one is as the converter writes it. If it had a password that gitleaks skips,
		// such as test, gitleaks would miss the first one too.
		"a login before one of an example": {
			docsText{"b": "curl https://example.com/ \\\n  -u 'admin:" + "aB3dE5gH'\n" +
				"curl -u 'john@permit.io:pw' https://example.com/"},
			1,
			docsFolder + "b.md:6 curl-auth-user",
		},
		// The name is as the converter writes it. Behind <YOUR_API_KEY>' gitleaks misses a secret.
		"a secret behind the name of a key": {
			docsText{"b": "curl -H 'authorization: Bearer {YOUR_API_KEY}'\n" +
				"CLIENT_SECRET=" + "aB3dE5gH" + "7kL9mN1pQ3rS5t"},
			1,
			docsFolder + "b.md:7 generic-api-key",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newDocsPush(t)
			p.staged(test.pages)
			p.git("commit", "--quiet", "--message=change")
			p.script(nil, "scan-secrets.sh", "HEAD^..HEAD").want(t, test.commit, "")
			code, files := 1, "found 1 secrets in the text of the docs"
			if name == "no key" {
				code, files = 0, test.output
			}
			for _, args := range [][]string{{}, {"HEAD^"}} {
				got := p.script(nil, "docs-scan.sh", args...)
				got.want(t, code, test.output)
				// Both scans run, whatever the first one finds.
				got.want(t, code, "gitleaks scanned 1 commits")
				got.want(t, code, files)
				if strings.Contains(got.output, plantedKey()) ||
					strings.Contains(got.output, "aB3dE5gH") {
					t.Error("the log holds the secret")
				}
			}
		})
	}
	t.Run("a key that a later commit removed", func(t *testing.T) {
		p := newDocsPush(t)
		for _, text := range []string{plantedKey(), "New."} {
			p.staged(docsText{"b": text})
			p.git("commit", "--quiet", "--message=change")
		}
		got := p.script(nil, "docs-scan.sh")
		got.want(t, 1, "gitleaks scanned 2 commits and found 1 secrets")
		got.want(t, 1, "found no secret in the text of the docs")
		p.script(nil, "docs-scan.sh", "HEAD^").want(t, 0, "gitleaks scanned 1 commits and found 0")
	})
	// The default rules of gitleaks leave out some folders, and it follows an ignore file in the
	// folder that it scans. Then it exits 0. When it says so, it also logs what it decodes, which
	// here is a key.
	t.Run("a key in a folder that gitleaks skips", func(t *testing.T) {
		p := newDocsPush(t)
		encoded := base64.StdEncoding.EncodeToString([]byte("token = " + plantedKey()))
		p.write(docsFolder+".gitleaksignore", docsFolder+"c.md:permit-api-key:6\n", 0o600)
		p.staged(docsText{
			"b": "Decode " + encoded, "c": plantedKey(), "how-to/node_modules/x": plantedKey(),
		})
		p.git("commit", "--quiet", "--message=change")
		got := p.script(nil, "docs-scan.sh")
		got.want(t, 2, "path="+docsFolder+"how-to/node_modules")
		got.want(t, 2, "fingerprint="+docsFolder+"c.md")
		got.want(t, 2, "the files were not scanned")
		if strings.Contains(got.output, plantedKey()) {
			t.Error("the log holds the secret")
		}
	})
	t.Run("an empty page", func(t *testing.T) {
		p := newDocsPush(t)
		p.write(docsFolder+"b.md", "", 0o600)
		p.commit()
		p.script(nil, "docs-scan.sh").want(t, 0, "found no secret in the text of the docs")
	})
	// gitleaks goes on after a file that it cannot read, and exits 0.
	for name, line := range map[string]string{
		"a file that gitleaks skips":  "3:01PM WRN skipping file: permission denied path=a.md",
		"an error that gitleaks logs": "3:01PM ERR could not read",
	} {
		t.Run(name, func(t *testing.T) {
			p := newDocsPush(t)
			p.staged(docsText{"b": "New."})
			p.git("commit", "--quiet", "--message=change")
			gitleaks := filepath.Join(p.dir, "bin", "gitleaks")
			if err := os.Remove(gitleaks); err != nil {
				t.Fatal(err)
			}
			write(t, gitleaks, "#!/usr/bin/env bash\n[[ $1 != dir ]] || echo '"+line+"'\nexec '"+
				filepath.Join(repoRoot(t), "bin", "gitleaks")+"' \"$@\"\n", 0o700)
			got := p.script(nil, "docs-scan.sh")
			got.want(t, 2, line)
			got.want(t, 2, "the files were not scanned")
		})
	}
	for name, test := range map[string]struct {
		prepare func(p docsPush)
		args    []string
		output  string
	}{
		"a page that is not committed": {
			func(p docsPush) { p.copyOf(newDay, docsText{"b": "New."}) }, nil, "has changes",
		},
		"no copy": {
			func(p docsPush) {
				p.git("rm", "--quiet", "-r", docsFolder)
				p.git("commit", "--quiet", "--message=change")
			}, nil, "there is no folder",
		},
		"a page with the name of an archive": {
			func(p docsPush) {
				p.staged(docsText{"v1.brief": "New."})
				p.git("commit", "--quiet", "--message=change")
			}, nil, "not all of the files were scanned",
		},
		"no commit": {func(docsPush) {}, []string{"HEAD"}, "the commits were not scanned"},
		"no gitleaks": {
			func(p docsPush) {
				p.commit()
				if err := os.Remove(filepath.Join(p.dir, "bin", "gitleaks")); err != nil {
					p.t.Fatal(err)
				}
			}, nil, "the commits were not scanned",
		},
		// The scan of the commits has the rules of the base, and that of the files has these.
		"rules that gitleaks cannot read": {
			func(p docsPush) {
				p.commit()
				p.write(".gitleaks.toml", "[[rules]]\nregex = '''('''\n", 0o600)
			}, nil, "the files were not scanned",
		},
		"two bases":     {func(docsPush) {}, []string{"HEAD^", "HEAD"}, "usage"},
		"an empty base": {func(docsPush) {}, []string{""}, "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newDocsPush(t)
			test.prepare(p)
			p.script(nil, "docs-scan.sh", test.args...).want(t, 2, test.output)
		})
	}
}

func TestDocsCommit(t *testing.T) {
	const committed = "github-actions[bot] <41898282+github-actions[bot]@users.noreply.github.com>"
	for name, test := range map[string]struct {
		prepare func(p docsPush)
		code    int
		output  string
		commits bool
	}{
		"a clean change": {
			func(p docsPush) { p.staged(docsText{"a": "Other text.", "b": "New."}) },
			0, "found no secret in the text of the docs", true,
		},
		"a key": {
			func(p docsPush) {
				p.staged(docsText{"a": "The key is " + plantedKey(), "b": "New."})
			},
			1, docsFolder + "a.md:6 permit-api-key", true,
		},
		"nothing staged": {
			func(p docsPush) { p.copyOf(newDay, docsText{"b": "New."}) },
			2, "nothing is staged", false,
		},
		"a staged file outside of the folder": {
			func(p docsPush) {
				p.write("internal/docs/x_test.go", "package docs\n", 0o600)
				p.git("add", "--all")
			},
			2, "a file outside of internal/docs/content/ is staged", false,
		},
		// git add skips a page whose name .gitignore has, without an error.
		"a page that is not in the commit": {
			func(p docsPush) {
				p.staged(docsText{"a": "Other text.", "b": "New."})
				p.git("reset", "--quiet", "--", docsFolder+"b.md")
			},
			2, "the commit has 3 pages, and about.json says 4", true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newDocsPush(t)
			test.prepare(p)
			p.refresh(nil, "commit").want(t, test.code, test.output)
			want := ""
			if test.commits {
				want = committed + " " + committed + " " + refreshTitle
			}
			got := p.git("log", "--format=%an <%ae> %cn <%ce> %s", "origin/main..HEAD")
			if got != want {
				t.Errorf("the commits are\n%s\nwant\n%s", got, want)
			}
			if p.pushed() != "" || p.stubs.calls() != "" {
				t.Errorf("the branch is at %q, after %q", p.pushed(), p.stubs.calls())
			}
		})
	}
}

// TestDocsPush runs the push for each state that the branch and its pull request can have.
func TestDocsPush(t *testing.T) {
	lastWeek := func(p docsPush) { p.branch(nil) }
	withQuestion := func(p docsPush) { p.branch(p.question) }
	// newer puts a commit on main that this checkout does not have, and returns it.
	newer := func(p docsPush) string {
		p.t.Helper()
		p.write("internal/other.go", "package other\n", 0o600)
		head := p.commit()
		p.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
		p.git("reset", "--quiet", "--hard", "HEAD^")
		return head
	}
	for name, test := range map[string]struct {
		prepare func(p docsPush)
		pulls   string
		env     []string
		args    []string
		code    int
		output  string
		calls   string
		// stays says that the branch of the remote is as before.
		stays bool
	}{
		"the first refresh": {
			output: "opened pull request 9", calls: lookForPull + signIn + openPull,
		},
		"an open pull request": {
			prepare: lastWeek, pulls: ours,
			output: "updated pull request 7", calls: lookForPull + signIn + editPull,
		},
		"an open pull request after a merged one": {
			prepare: lastWeek, pulls: mergedBefore + "," + ours,
			output: "updated pull request 7", calls: lookForPull + signIn + editPull,
		},
		"a branch that nobody opened a pull request with": {
			prepare: lastWeek, output: "opened pull request 9",
			calls: lookForPull + signIn + openPull,
		},
		"a pull request of a fork": {
			pulls: fork, output: "opened pull request 9", calls: lookForPull + signIn + openPull,
		},
		"a pull request of a fork, and ours": {
			prepare: lastWeek, pulls: fork + "," + ours,
			output: "updated pull request 7", calls: lookForPull + signIn + editPull,
		},
		// The approval would stay, and nobody has read the new text.
		"an approved pull request": {
			prepare: lastWeek, pulls: approved, code: 1,
			output: "approved pull request 7", calls: lookForPull, stays: true,
		},
		"a pull request that one approved and one refused": {
			prepare: lastWeek, pulls: approvedByOne, code: 1,
			output: "approved pull request 7", calls: lookForPull, stays: true,
		},
		"a pull request that somebody refused": {
			prepare: lastWeek, pulls: refused,
			output: "updated pull request 7", calls: lookForPull + signIn + editPull,
		},
		"somebody's change on the pull request": {
			prepare: withQuestion, pulls: ours, code: 1,
			output: "internal/docs/questions.jsonl", calls: lookForPull, stays: true,
		},
		// Without an app, somebody can change the branch before there is a pull request.
		"somebody's change before the pull request": {
			prepare: withQuestion, code: 1, output: "or delete the branch",
			calls: lookForPull, stays: true,
		},
		// GitHub keeps the branch, and main has the change in a commit of its own.
		"a pull request that was merged": {
			prepare: withQuestion, pulls: merged,
			output: "opened pull request 9", calls: lookForPull + signIn + openPull,
		},
		"a pull request that was closed": {
			prepare: withQuestion, pulls: closed,
			output: "opened pull request 9", calls: lookForPull + signIn + openPull,
		},
		"somebody's change after the merge": {
			prepare: withQuestion, pulls: mergedBefore, code: 1,
			output: "internal/docs/questions.jsonl", calls: lookForPull, stays: true,
		},
		"somebody's change on a pull request that replaces a closed one": {
			prepare: withQuestion, pulls: closed + "," + ours, code: 1,
			output: "Merge or close it", calls: lookForPull, stays: true,
		},
		"somebody's change, and a closed pull request of a fork": {
			prepare: withQuestion, pulls: closedFork, code: 1,
			output: "or delete the branch", calls: lookForPull, stays: true,
		},
		"a pull request behind main": {
			prepare: func(p docsPush) {
				p.branch(nil)
				newer(p)
				p.git("fetch", "--quiet", "origin")
			},
			pulls: ours, output: "updated pull request 7", calls: lookForPull + signIn + editPull,
		},
		"a pull request with a newer main merged into it": {
			prepare: func(p docsPush) {
				head := newer(p)
				p.branch(func() { p.git("merge", "--quiet", "--no-edit", head) })
			},
			pulls: ours, output: "updated pull request 7", calls: lookForPull + signIn + editPull,
		},
		"a branch that moves before the push": {
			prepare: func(p docsPush) {
				p.branch(nil)
				p.remote.git("update-ref", refreshBranch, "refs/heads/main")
			},
			pulls: ours, code: 2, output: "could not be pushed", calls: lookForPull + signIn,
			stays: true,
		},
		"a branch that appears before the push": {
			prepare: func(p docsPush) {
				p.remote.git("update-ref", refreshBranch, "refs/heads/main")
			},
			code: 2, output: "could not be pushed", calls: lookForPull + signIn, stays: true,
		},
		// A re-run starts from the commit of the first run.
		"a re-run after the merge": {
			prepare: docsPush.merge, pulls: merged, code: 1,
			output: "a re-run starts from the old one", stays: true,
		},
		"no app": {args: []string{"push"}, output: "Pushed", calls: lookForPull + signIn},
		"no app, and somebody's change": {
			prepare: withQuestion, args: []string{"push"}, code: 1,
			output: "or delete the branch", calls: lookForPull, stays: true,
		},
		"no description": {
			args: []string{"push", "missing.md"}, code: 2, output: "there is no file", stays: true,
		},
		"no token": {
			env: []string{"GH_TOKEN="}, code: 2, output: "GH_TOKEN is not set", stays: true,
		},
		"no repository": {
			env: []string{"GITHUB_REPOSITORY="}, code: 2, output: "GITHUB_REPOSITORY is not set",
			stays: true,
		},
		"pull requests that cannot be listed": {
			env: []string{"GH_FAILS=pr list"}, code: 2, output: "could not be listed",
			calls: lookForPull, stays: true,
		},
		"a pull request that cannot be opened": {
			env: []string{"GH_FAILS=--method POST"}, code: 2, output: "could not be opened",
			calls: lookForPull + signIn + openPull,
		},
		"a pull request that cannot be updated": {
			prepare: lastWeek, pulls: ours,
			env: []string{"GH_FAILS=--method PATCH"}, code: 2, output: "could not be updated",
			calls: lookForPull + signIn + editPull,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newDocsPush(t)
			if test.prepare != nil {
				test.prepare(p)
			}
			p.pulls(test.pulls)
			p.staged(docsText{"a": "Text of this week."})
			p.git("commit", "--quiet", "--message="+refreshTitle)
			before, main := p.pushed(), p.remote.git("rev-parse", "refs/heads/main")
			description := filepath.Join(p.stubs.dir, "description.md")
			args := test.args
			if args == nil {
				args = []string{"push", description}
			}
			p.refresh(test.env, args...).want(t, test.code, test.output)
			want := p.git("rev-parse", "HEAD")
			if test.stays {
				want = before
			}
			if got := p.pushed(); got != want {
				t.Errorf("the branch is at %q, want %q", got, want)
			}
			if p.remote.git("rev-parse", "refs/heads/main") != main {
				t.Error("main has moved")
			}
			calls := strings.ReplaceAll(p.stubs.calls(), description, "description.md")
			if calls != test.calls {
				t.Errorf("the script called\n%s\nwant\n%s", calls, test.calls)
			}
			if test.code != 0 || !strings.Contains(test.calls, "--method") {
				return
			}
			body := read(t, filepath.Join(p.stubs.dir, "body.md"))
			if body != "The description.\n" {
				t.Errorf("the pull request says %q", body)
			}
		})
	}
	p := newDocsPush(t)
	for _, args := range [][]string{
		{}, {"merge"}, {"commit", "x"}, {"push", "x", "y"}, {"push", ""}, {"unchanged", "x"},
	} {
		p.refresh(nil, args...).want(t, 2, "usage")
	}
}

// TestDocsLeftOver has the docs back at the text of main, as after a correction there. The branch
// still has the text from before it, which nobody may merge by mistake.
func TestDocsLeftOver(t *testing.T) {
	// One checkout is enough, as this changes nothing.
	p, none := newDocsPush(t), newDocsPush(t)
	p.branch(nil)
	for name, test := range map[string]struct {
		noBranch bool
		pulls    string
		env      []string
		code     int
		output   string
		calls    string
	}{
		"no branch": {
			noBranch: true, output: "has no text of the docs that is left", calls: lookForPull,
		},
		"a pull request that was merged": {
			pulls: merged, output: "has no text of the docs that is left", calls: lookForPull,
		},
		"a pull request that was closed": {
			pulls: closed, output: "has no text of the docs that is left", calls: lookForPull,
		},
		"an open pull request": {
			pulls: ours, code: 1, output: "Close pull request 7", calls: lookForPull,
		},
		"an open pull request that replaces a closed one": {
			pulls: closed + "," + ours, code: 1, output: "Close pull request 7", calls: lookForPull,
		},
		"no pull request": {
			code: 1, output: "Delete the branch ci/docs-refresh", calls: lookForPull,
		},
		"a commit after the merge": {
			pulls: mergedBefore, code: 1, output: "Delete the branch ci/docs-refresh",
			calls: lookForPull,
		},
		"a closed pull request of a fork": {
			pulls: closedFork, code: 1, output: "Delete the branch ci/docs-refresh",
			calls: lookForPull,
		},
		"pull requests that cannot be listed": {
			env: []string{"GH_FAILS=pr list"}, code: 2, output: "could not be listed",
			calls: lookForPull,
		},
		"no token":      {env: []string{"GH_TOKEN="}, code: 2, output: "GH_TOKEN is not set"},
		"no repository": {env: []string{"GITHUB_REPOSITORY="}, code: 2, output: "is not set"},
	} {
		t.Run(name, func(t *testing.T) {
			p := p
			if test.noBranch {
				p = none
			}
			p.t, p.stubs, p.remote.t = t, newStubs(t), t
			p.stubs.write("gh", ghPullsStub)
			p.pulls(test.pulls)
			before := p.pushed()
			p.refresh(test.env, "unchanged").want(t, test.code, test.output)
			if got := p.pushed(); got != before {
				t.Errorf("the branch moved from %q to %q", before, got)
			}
			if calls := p.stubs.calls(); calls != test.calls {
				t.Errorf("the script called\n%s\nwant\n%s", calls, test.calls)
			}
		})
	}
	// As when somebody merged the same text by hand. Only the day differs.
	t.Run("a branch with the text of main", func(t *testing.T) {
		p := newDocsPush(t)
		p.branch(func() { p.copyOf("2027-01-01", docsText{"a": "Text."}) })
		for _, pulls := range []string{"", ours} {
			p.pulls(pulls)
			p.refresh(nil, "unchanged").want(t, 0, "has no text of the docs that is left")
		}
	})
	t.Run("a re-run after the merge", func(t *testing.T) {
		p := newDocsPush(t)
		p.merge()
		p.pulls(merged)
		p.refresh(nil, "unchanged").want(t, 1, "a re-run starts from the old one")
	})
}

func TestDocsRefreshWorkflow(t *testing.T) {
	const (
		changed = "steps.changes.outputs.changed == 'true'"
		withApp = changed + " && vars.DOCS_REFRESH_APP_CLIENT_ID != ''"
		noApp   = changed + " && vars.DOCS_REFRESH_APP_CLIENT_ID == ''"
		scripts = ".github/scripts/"
	)
	w := workflows(t)["docs-refresh.yml"]
	var file struct {
		On struct {
			Schedule []struct {
				Cron string `yaml:"cron"`
			} `yaml:"schedule"`
		} `yaml:"on"`
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	readYAML(t, ".github/workflows/docs-refresh.yml", &file)
	// GitHub delays and drops runs at the start of an hour.
	weekly := regexp.MustCompile(`^[1-9]\d? \d+ \* \* 1$`)
	if _, ok := w.On["workflow_dispatch"]; !ok || len(w.On) != 2 ||
		len(file.On.Schedule) != 1 || !weekly.MatchString(file.On.Schedule[0].Cron) {
		t.Errorf("the triggers are %v, want each Monday and workflow_dispatch", w.On)
	}
	if w.Concurrency["group"] != "${{ github.workflow }}" ||
		w.Concurrency["cancel-in-progress"] != "false" {
		t.Errorf("the concurrency is %v, want one run at a time", w.Concurrency)
	}
	if got := slices.Sorted(maps.Keys(w.Jobs)); !slices.Equal(got,
		[]string{"convert", "notify", "notify-branch", "propose"}) {
		t.Errorf("the jobs are %q", got)
	}
	permissions := func(j job) map[string]string {
		var found map[string]string
		if err := j.Permissions.Decode(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	message := regexp.MustCompile(`^echo "[^"$` + "`" + `\\]*"$`)
	// Each command and action that a job runs, in order, with the condition of its step. There is
	// no other, so nothing merges the pull request, and only the first job reads the site.
	runs := func(j job) []string {
		var found []string
		for _, s := range j.Steps {
			what, _, _ := strings.Cut(s.Uses, "@")
			if s.Run != "" {
				what = message.ReplaceAllString(strings.TrimSpace(s.Run), "echo")
			}
			found = append(found, what+" if "+s.If)
		}
		return found
	}

	convert := w.Jobs["convert"]
	if convert.If != "github.ref == 'refs/heads/main'" || convert.Environment != "" ||
		!maps.Equal(permissions(convert), map[string]string{"contents": "read"}) {
		t.Errorf("convert runs if %q in the environment %q with %v", convert.If,
			convert.Environment, permissions(convert))
	}
	node := file.Jobs["convert"]
	text, err := yaml.Marshal(&node)
	if err != nil {
		t.Fatal(err)
	}
	if found := regexp.MustCompile(`secrets\W|github\.token|GITHUB_TOKEN|GH_TOKEN|toJSON`).
		FindString(string(text)); found != "" {
		t.Errorf("convert reads what other sites wrote, and has %q", found)
	}
	if got, want := runs(convert), []string{
		"actions/checkout if ", "actions/setup-go if ",
		scripts + `docs-download.sh "$RUNNER_TEMP/download" if `,
		scripts + `guard.sh go -C tools run ./cmd/docstext "$RUNNER_TEMP/download" ` +
			`"$RUNNER_TEMP/content" if `,
		"echo if failure() && steps.text.outcome == 'failure'",
		"actions/upload-artifact if ",
	}; !slices.Equal(got, want) {
		t.Errorf("convert runs\n%q, want\n%q", got, want)
	}

	propose := w.Jobs["propose"]
	var needs string
	if err := propose.Needs.Decode(&needs); err != nil || needs != "convert" || propose.If != "" {
		t.Errorf("propose needs %q if %q: %v", needs, propose.If, err)
	}
	if propose.Environment != "docs-refresh" || !maps.Equal(permissions(propose),
		map[string]string{"contents": "write", "pull-requests": "read"}) {
		t.Errorf("propose has the environment %q and %v", propose.Environment, permissions(propose))
	}
	if got, want := runs(propose), []string{
		"actions/checkout if ", scripts + "fetch-tool.sh gitleaks if ",
		"actions/download-artifact if ",
		scripts + `docs-changes.sh "$RUNNER_TEMP/content" "$RUNNER_TEMP/description.md" if `,
		scripts + "docs-refresh.sh commit if " + changed,
		// An excerpt can have a secret, so the public summary comes after the scan.
		`cat "$RUNNER_TEMP/description.md" >>"$GITHUB_STEP_SUMMARY" if ` + changed,
		"actions/create-github-app-token if " + withApp,
		scripts + `docs-refresh.sh push "$RUNNER_TEMP/description.md" if ` + withApp,
		scripts + "docs-refresh.sh push if " + noApp,
		scripts + "docs-refresh.sh unchanged if steps.changes.outputs.changed == 'false'",
	}; !slices.Equal(got, want) {
		t.Errorf("propose runs\n%q, want\n%q", got, want)
	}
	tokens := map[string]string{}
	var kept, taken any
	for _, s := range slices.Concat(convert.Steps, propose.Steps) {
		switch {
		case strings.Contains(s.Uses, "create-github-app-token@"):
			if want := map[string]any{
				"client-id":                "${{ vars.DOCS_REFRESH_APP_CLIENT_ID }}",
				"private-key":              "${{ secrets.DOCS_REFRESH_APP_PRIVATE_KEY }}",
				"permission-contents":      "write",
				"permission-pull-requests": "write",
			}; !maps.Equal(s.With, want) || s.ID != "app" {
				t.Errorf("the token %s is made with %v, want %v", s.ID, s.With, want)
			}
		case strings.Contains(s.Uses, "upload-artifact@"):
			kept = s.With["name"]
			if s.With["path"] != "${{ runner.temp }}/content" ||
				s.With["if-no-files-found"] != "error" || s.With["retention-days"] != 1 {
				t.Errorf("convert keeps %v", s.With)
			}
		case strings.Contains(s.Uses, "download-artifact@"):
			taken = s.With["name"]
			if s.With["path"] != "${{ runner.temp }}/content" {
				t.Errorf("propose takes %v", s.With)
			}
		}
		for name, value := range s.Env {
			tokens[strings.TrimPrefix(s.Run, scripts)+" "+name] = value
		}
	}
	if kept == nil || kept != taken {
		t.Errorf("convert keeps the artifact %v, and propose takes %v", kept, taken)
	}
	const refresh, push = "docs-refresh.sh ", "docs-refresh.sh push"
	if want := map[string]string{
		push + ` "$RUNNER_TEMP/description.md" GH_TOKEN`: "${{ steps.app.outputs.token }}",
		push + " GH_TOKEN":             "${{ github.token }}",
		refresh + "unchanged GH_TOKEN": "${{ github.token }}",
	}; !maps.Equal(tokens, want) {
		t.Errorf("the variables of the steps are %v, want %v", tokens, want)
	}

	// Without always(), no message would come after a failure.
	if got, want := w.Jobs["notify"].If, "always() && github.ref == 'refs/heads/main' && "+
		"(needs.convert.result != 'success' || needs.propose.result != 'success')"; got != want {
		t.Errorf("notify runs if %q, want %q", got, want)
	}
	if propose.Outputs["branch"] != "${{ steps.branch.outcome }}" ||
		w.Jobs["notify-branch"].If != "needs.propose.outputs.branch == 'success'" ||
		!slices.ContainsFunc(propose.Steps, func(s step) bool {
			return s.ID == "branch" && s.If == noApp
		}) {
		t.Error("nobody is told of a branch without a pull request")
	}
}
