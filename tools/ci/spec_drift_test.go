package ci

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	driftTitle = "The published API specifications differ from the pinned ones"
	apiPath    = "/v2/openapi.json"
	pdpPath    = "/v0.10.0-rc2/openapi.json"
)

// ghDriftStub answers a call from the file of its kind, and fails when there is none. It keeps the
// text of the issue that it is given.
const ghDriftStub = `#!/usr/bin/env bash
printf 'gh %s\n' "$*" >>"$STUB/calls"
case $* in
*repos/permitio/PDP/contents/api*) answer=versions.json ;;
*'issues?'*) answer=issues.json ;;
*'--method PATCH'*) answer=updated ;;
*'--method POST'*) answer=created ;;
*) answer=unexpected ;;
esac
for argument in "$@"; do
  [[ $argument != body=@* ]] || cp "${argument#body=@}" "$STUB/body.md"
done
cat "$STUB/$answer"
`

// brokenCat fails for the files that the script shows.
const brokenCat = `#!/usr/bin/env bash
[[ $1 != */report.md && $1 != */errors ]] && exec /bin/cat "$@"
exit 1
`

// pinnedSpec returns the text of a pinned specification.
func pinnedSpec(t *testing.T, name string) string {
	t.Helper()
	return read(t, filepath.Join(repoRoot(t), "internal", "catalog", "spec", name))
}

// changedSpec returns a pinned specification with its paths changed.
func changedSpec(t *testing.T, name string, change func(paths map[string]any)) string {
	t.Helper()
	var spec map[string]any
	if err := json.Unmarshal([]byte(pinnedSpec(t, name)), &spec); err != nil {
		t.Fatal(err)
	}
	paths, ok := spec["paths"].(map[string]any)
	if !ok {
		t.Fatalf("%s has no paths", name)
	}
	change(paths)
	changed, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return string(changed)
}

// directories returns the answer of GitHub that lists them.
func directories(names ...string) string {
	entries := []string{`{"name": "v99.0.0", "type": "file"}`, `{"name": "latest", "type": "dir"}`}
	for _, name := range names {
		entries = append(entries, fmt.Sprintf(`{"name": %q, "type": "dir"}`, name))
	}
	return "[" + strings.Join(entries, ", ") + "]"
}

// issue returns an issue of GitHub's answer, with more fields.
func issue(number int, title, more string) string {
	return fmt.Sprintf(`{"number": %d, "title": %q%s}`, number, title, more)
}

// TestSpecDrift runs the script in this repository, with a stand-in for gh and the published
// specifications on a local server.
func TestSpecDrift(t *testing.T) {
	root := repoRoot(t)
	script := filepath.Join(root, ".github", "scripts", "spec-drift.sh")
	api, pdp := pinnedSpec(t, "permit-api.json"), pinnedSpec(t, "pdp.json")
	added := changedSpec(t, "permit-api.json", func(paths map[string]any) {
		paths["/v2/@octocat"] = map[string]any{
			"get": map[string]any{"operationId": "x\n::error::planted"},
		}
	})
	const addedLine = "\n- `x???error??planted`: `GET /v2/?octocat`\n"
	refused := changedSpec(t, "permit-api.json", func(paths map[string]any) {
		paths["/x\n::error::planted\n"] = map[string]any{"trace": map[string]any{}}
	})
	env := goEnv(t)
	// Once, so that the cases below, which run at once, do not each compile the command anew.
	build := []string{"build", "-o", os.DevNull, "./internal/catalog/gen"}
	run(t, root, env, "go", build...).want(t, 0, "")

	const (
		none   = ""
		opened = "--method POST repos/o/r/issues -f title=" + driftTitle +
			" -F body=@body.md --jq .number"
		updated = "--method PATCH repos/o/r/issues/7 -F body=@body.md --silent"
		told    = "\ngh api --method POST repos/o/r/issues/7/comments" +
			" -f body=The list has changed. --silent"
		openIssue = "an open issue is updated"
	)
	type published map[string]string
	for name, test := range map[string]struct {
		served published
		// files of the stand-in for gh, in place of those that answer well.
		files map[string]string
		env   []string
		code  int
		// output is a part of what the script itself says.
		output string
		// write is the call that writes the issue, and body a part of the text it gives.
		write, body string
	}{
		"no drift": {served: published{apiPath: api, pdpPath: pdp}, output: "have the operations"},
		"drift opens an issue": {
			served: published{apiPath: added, pdpPath: pdp}, code: 1,
			output: "opened issue 9", write: opened, body: addedLine,
		},
		"drift of the PDP": {
			served: published{apiPath: api, pdpPath: changedSpec(t, "pdp.json",
				func(paths map[string]any) { delete(paths, "/allowed/bulk") })},
			code: 1, output: "opened issue 9", write: opened, body: "`POST /allowed/bulk`",
		},
		openIssue: {
			served: published{apiPath: added, pdpPath: pdp},
			// gh writes an array for each page.
			files: map[string]string{
				"issues.json": "[" + issue(3, "Another", "") + "]" +
					"[" + issue(7, driftTitle, "") + "]",
			},
			code: 1, output: "updated issue 7", write: updated + told, body: addedLine,
		},
		"what is not the issue": {
			served: published{apiPath: added, pdpPath: pdp},
			files: map[string]string{"issues.json": "[" + issue(3, driftTitle+".", "") + ", " +
				issue(4, driftTitle, `, "pull_request": {"url": "https://x.test"}`) + "]"},
			code: 1, output: "opened issue 9", write: opened, body: addedLine,
		},
		"the highest version": {
			served: published{apiPath: api, "/v0.10.0/openapi.json": pdp},
			files: map[string]string{"versions.json": directories(
				"v0.10.0-rc2", "v0.10.0", "v0.10.0-rc10", "v0.9.0")},
			output: "have the operations",
		},
		"the highest candidate": {
			served: published{apiPath: api, "/v0.10.0-rc10/openapi.json": pdp},
			files: map[string]string{
				"versions.json": directories("v0.10.0-rc10", "v0.9.0", "v0.10.0-rc2"),
			},
			output: "have the operations",
		},
		"no specification of the Permit API": {
			served: published{pdpPath: pdp}, code: 2,
			output: "/v2/openapi.json could not be fetched",
		},
		"no specification of the PDP": {
			served: published{apiPath: api}, code: 2,
			output: "/v0.10.0-rc2/openapi.json could not be fetched",
		},
		"a redirect to plain HTTP": {
			served: published{apiPath: "redirect:/moved", "/moved": api, pdpPath: pdp}, code: 2,
			output: "/v2/openapi.json could not be fetched",
		},
		"a closed port": {
			served: published{pdpPath: pdp}, env: []string{"PERMIT_API_URL=http://127.0.0.1:1"},
			code: 2, output: "http://127.0.0.1:1/v2/openapi.json could not be fetched",
		},
		"an empty specification": {
			served: published{apiPath: added, pdpPath: ""}, code: 2,
			output: "could not be compared",
		},
		"HTML": {
			served: published{apiPath: "<!DOCTYPE html>", pdpPath: pdp}, code: 2,
			output: "could not be compared",
		},
		"a specification that is refused": {
			served: published{apiPath: refused, pdpPath: pdp}, code: 2,
			output: "could not be compared",
		},
		"a report that cannot be shown": {
			served: published{apiPath: added, pdpPath: pdp},
			files:  map[string]string{"cat": brokenCat}, code: 2,
			output: "the report could not be shown",
		},
		"errors that cannot be shown": {
			served: published{apiPath: refused, pdpPath: pdp},
			files:  map[string]string{"cat": brokenCat}, code: 2,
			output: "could not be compared",
		},
		"no version": {
			files: map[string]string{"versions.json": directories()}, code: 2,
			output: "lists no version",
		},
		"a version of another form": {
			files: map[string]string{"versions.json": directories("v0.9.0", "v1.0.0/../..")},
			code:  2, output: "one that is not like",
		},
		"versions that cannot be listed": {
			files: map[string]string{"versions.json": none}, code: 2, output: "could not be listed",
		},
		"issues that cannot be listed": {
			served: published{apiPath: added, pdpPath: pdp},
			files:  map[string]string{"issues.json": none}, code: 2,
			output: "open issues could not be listed",
		},
		"an issue that cannot be opened": {
			served: published{apiPath: added, pdpPath: pdp},
			files:  map[string]string{"created": none}, code: 2,
			output: "could not be opened", write: opened, body: addedLine,
		},
		"an issue that cannot be updated": {
			served: published{apiPath: added, pdpPath: pdp},
			files: map[string]string{
				"updated": none, "issues.json": "[" + issue(7, driftTitle, "") + "]",
			},
			code: 2, output: "could not be updated", write: updated, body: addedLine,
		},
		"a comment that cannot be written": {
			served: published{apiPath: added, pdpPath: pdp},
			files: map[string]string{
				"created": none, "issues.json": "[" + issue(7, driftTitle, "") + "]",
			},
			code: 2, output: "the comment that says so could not be written",
			write: updated + told, body: addedLine,
		},
		"no token": {env: []string{"GH_TOKEN="}, code: 2, output: "GH_TOKEN is not set"},
		"no repository": {
			env: []string{"GITHUB_REPOSITORY="}, code: 2, output: "GITHUB_REPOSITORY is not set",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					spec, ok := test.served[r.URL.Path]
					if !ok {
						http.NotFound(w, r)
						return
					}
					if moved, ok := strings.CutPrefix(spec, "redirect:"); ok {
						http.Redirect(w, r, moved, http.StatusFound)
						return
					}
					_, _ = w.Write([]byte(spec))
				}))
			defer server.Close()
			s := newStubs(t)
			s.write("gh", ghDriftStub)
			files := map[string]string{
				"versions.json": directories("v0.9.0", "v0.10.0-rc2"), "issues.json": "[]",
				"created": "9\n", "updated": "\n",
			}
			maps.Copy(files, test.files)
			for file, content := range files {
				if content != none {
					s.write(file, content)
				}
			}
			own := slices.Concat(s.env(env...), []string{
				"GH_TOKEN=t", "GITHUB_REPOSITORY=o/r",
				"PERMIT_API_URL=" + server.URL, "PDP_API_URL=" + server.URL,
			}, test.env)
			got := run(t, t.TempDir(), own, script)
			got.want(t, test.code, "")
			outside := unguarded(got.output)
			if name == "a specification that is refused" {
				got.want(t, test.code, "\n::error::planted\n")
			}
			if !strings.Contains(outside, test.output) || strings.Contains(outside, "planted") {
				t.Errorf("the script does not say %q, or shows a planted text outside the block"+
					" of guard.sh:\n%s", test.output, got.output)
			}
			checkIssueCalls(t, s, test.write, test.body)
			if name != openIssue {
				return
			}
			// The same list again, with the line ends of the website of GitHub, needs no comment.
			text := strings.ReplaceAll(read(t, filepath.Join(s.dir, "body.md")), "\n", "\r\n")
			s.write("issues.json", "["+issue(7, driftTitle, fmt.Sprintf(`, "body": %q`, text))+"]")
			s.write("calls", "")
			run(t, t.TempDir(), own, script).want(t, test.code, test.output)
			checkIssueCalls(t, s, updated, test.body)
		})
	}
	t.Cleanup(func() {
		if pinnedSpec(t, "permit-api.json") != api || pinnedSpec(t, "pdp.json") != pdp {
			t.Error("the script changed a pinned specification")
		}
	})
}

// checkIssueCalls checks that the script wrote one issue, with that call and with body in its text,
// or none when write is empty. Before it writes one, it has to look for its own open issue.
func checkIssueCalls(t *testing.T, s stubs, write, body string) {
	t.Helper()
	calls := s.calls()
	if write == "" {
		if strings.Contains(calls, "--method") {
			t.Errorf("the script wrote an issue:\n%s", calls)
		}
		return
	}
	calls = regexp.MustCompile(`@\S+/body\.md`).ReplaceAllString(calls, "@body.md")
	want := "gh api repos/permitio/PDP/contents/api?ref=gh-pages\n" +
		"gh api repos/o/r/issues?state=open&creator=github-actions%5Bbot%5D&per_page=100" +
		" --paginate\ngh api " + write + "\n"
	if calls != want {
		t.Errorf("the script called\n%s\nwant\n%s", calls, want)
	}
	text := read(t, filepath.Join(s.dir, "body.md"))
	if !strings.Contains(text, body) || strings.Contains(text, "@") {
		t.Errorf("the text of the issue does not have %q, or has a mention:\n%s", body, text)
	}
}

func TestSpecDriftWorkflow(t *testing.T) {
	w := workflows(t)["spec-drift.yml"]
	if _, ok := w.On["workflow_dispatch"]; !ok || w.On["schedule"] == nil || len(w.On) != 2 {
		t.Errorf("the triggers are %v, want schedule and workflow_dispatch", w.On)
	}
	// With the branch in the group, runs on two branches could each open an issue.
	if group := w.Concurrency["group"]; group != "${{ github.workflow }}" ||
		w.Concurrency["cancel-in-progress"] != "false" {
		t.Errorf("the concurrency is %v, want one run at a time", w.Concurrency)
	}
	var permissions map[string]string
	node := w.Jobs["compare"].Permissions
	if err := node.Decode(&permissions); err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) != 1 || len(permissions) != 2 || permissions["contents"] != "read" ||
		permissions["issues"] != "write" {
		t.Errorf("there are %d jobs, with the permissions %v", len(w.Jobs), permissions)
	}
	const want = ".github/scripts/allow-findings.sh .github/scripts/spec-drift.sh"
	if !slices.ContainsFunc(w.Jobs["compare"].Steps, func(s step) bool {
		return s.Run == want && s.Env["GH_TOKEN"] == "${{ github.token }}"
	}) {
		t.Errorf("no step runs %q with GH_TOKEN", want)
	}
	info, err := os.Stat(filepath.Join(repoRoot(t), ".github", "scripts", "spec-drift.sh"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("spec-drift.sh is not executable: %v", err)
	}
}
