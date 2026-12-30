package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// thePDP has the paths of a PDP that a catalog has.
func thePDP() string {
	return strings.Join([]string{
		get("/allowed", "allowed", ""), get("/allowed/bulk", "bulk", ""),
		get("/authorized_users", "users", ""), get("/user-permissions", "permissions", ""),
	}, ", ")
}

// specs returns a directory with the two specifications.
func specs(t *testing.T, api, pdp []byte) string {
	t.Helper()
	directory := t.TempDir()
	for name, spec := range map[string][]byte{"permit-api.json": api, "pdp.json": pdp} {
		if err := os.WriteFile(filepath.Join(directory, name), spec, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// compared runs the command on two directories and returns its exit code and what it wrote.
func compared(t *testing.T, pinned, published string) (code int, report, failure string) {
	t.Helper()
	var out, errs bytes.Buffer
	code = driftCommand([]string{"drift", pinned, published}, &out, &errs)
	return code, out.String(), errs.String()
}

func TestThePinnedSpecificationsDoNotDriftFromThemselves(t *testing.T) {
	t.Parallel()
	code, report, failure := compared(t, "../spec", "../spec")
	if code != 0 || report != "" || failure != "" {
		t.Errorf("exit code %d, want 0; it wrote %q and %q", code, report, failure)
	}
}

// TestDrift changes one of the specifications. Want has the lines of the report that name an
// operation or count some, and is empty when nothing drifted.
func TestDrift(t *testing.T) {
	t.Parallel()
	const number = `"A": {"type": "integer"}`
	pdp := thePDP()
	api := answering(ref("A"))
	through := `"A": {"items": ` + ref("B") + `}, "B": {"enum": ["x"`
	for name, test := range map[string]struct {
		pinned, published [2]string // The paths and the schemas of the Permit API.
		pdp               string    // The published paths of the PDP, or none for the pinned ones.
		want              []string
	}{
		"nothing": {pinned: [2]string{api, number}, published: [2]string{api, number}},
		"an added operation": {
			pinned: [2]string{api, number},
			published: [2]string{
				api + `, "/b/{b_id}": {"delete": {"operationId": "delete_b"}}`, number,
			},
			want: []string{"Added: 1", "- `delete_b`: `DELETE /b/{b_id}`"},
		},
		"a removed operation": {
			pinned:    [2]string{api + ", " + get("/b", "b", ""), number},
			published: [2]string{api, number},
			want:      []string{"Removed: 1", "- `b`: `GET /b`"},
		},
		"a changed operation": {
			pinned:    [2]string{get("/a", "a", ""), ""},
			published: [2]string{get("/a", "a", `, "deprecated": true`), ""},
			want:      []string{"Changed: 1", "- `a`: `GET /a`"},
		},
		"an operation at another path": {
			pinned:    [2]string{get("/a", "a", ""), ""},
			published: [2]string{get("/b", "a", ""), ""},
			want:      []string{"Changed: 1", "- `a`: `GET /b`"},
		},
		"an operation with another id": {
			pinned:    [2]string{get("/a", "a", ""), ""},
			published: [2]string{get("/a", "b", ""), ""},
			want:      []string{"Added: 1", "- `b`: `GET /a`", "Removed: 1", "- `a`: `GET /a`"},
		},
		"a schema that one operation reaches through another": {
			pinned:    [2]string{api + ", " + get("/b", "b", ""), through + `]}`},
			published: [2]string{api + ", " + get("/b", "b", ""), through + `, "y"]}`},
			want:      []string{"Changed: 1", "- `a`: `GET /a`"},
		},
		"a schema that no operation reaches": {
			pinned:    [2]string{api, number},
			published: [2]string{api, number + `, "Unused": {"type": "null"}`},
		},
		"examples and titles": {
			pinned: [2]string{api, `"A": {"type": "string", "example": "1", "title": "A"}`},
			published: [2]string{
				api, `"A": {"examples": ["3"], "type": "string", "example": "2", "title": "B"}`,
			},
		},
		"a removed path of the PDP": {
			pinned: [2]string{api, number}, published: [2]string{api, number},
			pdp:  strings.Replace(pdp, `"/allowed/bulk"`, `"/allowed/other"`, 1),
			want: []string{"Removed: 1", "- `bulk`: `GET /allowed/bulk`"},
		},
		"every path of the PDP": {
			pinned: [2]string{api, number}, published: [2]string{api, number},
			pdp: get("/other", "other", ""),
			want: []string{
				"Removed: 4", "- `allowed`: `GET /allowed`", "- `bulk`: `GET /allowed/bulk`",
				"- `permissions`: `GET /user-permissions`", "- `users`: `GET /authorized_users`",
			},
		},
		"a path of the PDP that the catalog does not have": {
			pinned: [2]string{api, number}, published: [2]string{api, number},
			pdp: pdp + `, "/other": {"parameters": []}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if test.pdp == "" {
				test.pdp = pdp
			}
			pinned := specs(t, specification(test.pinned[0], test.pinned[1]),
				specification(pdp, ""))
			published := specs(t, specification(test.published[0], test.published[1]),
				specification(test.pdp, ""))
			code, report, failure := compared(t, pinned, published)
			var got []string
			for line := range strings.Lines(report) {
				if strings.Contains(line, ": ") {
					got = append(got, strings.TrimPrefix(strings.TrimSpace(line), "### "))
				}
			}
			if strings.Join(got, "\n") != strings.Join(test.want, "\n") || failure != "" {
				t.Errorf("it wrote %q and the lines %q, want %q", failure, got, test.want)
			}
			if want := min(len(test.want), 1); code != want {
				t.Errorf("exit code %d, want %d", code, want)
			}
			if _, again, _ := compared(t, pinned, published); again != report {
				t.Errorf("the same specifications gave another report:\n%s\n%s", report, again)
			}
		})
	}
}

// TestDriftDoesNotComplete has specifications that cannot be compared. None of them is drift, and
// none is the lack of it.
func TestDriftDoesNotComplete(t *testing.T) {
	t.Parallel()
	api, pdp := specification(answering("{}"), ""), specification(thePDP(), "")
	for name, test := range map[string]struct{ spec, want string }{
		"empty":     {"", "unexpected end of JSON input"},
		"HTML":      {"<!DOCTYPE html><title>Not found</title>", "invalid character '<'"},
		"no paths":  {"{}", "the specification has no paths"},
		"null":      {"null", "the specification has no paths"},
		"truncated": {string(pdp[:len(pdp)/2]), "unexpected end of JSON input"},
		"refused": {
			string(specification(`"/allowed": {"head": {"operationId": "a"}}`, "")),
			`/allowed has "head"`,
		},
		"schemas by name that are none": {
			string(specification(get("/allowed", "a",
				`, "responses": {"200": `+jsonContent(`{"properties": 1}`)+`}`), "")),
			"holds something else",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			good, spec := specs(t, api, pdp), []byte(test.spec)
			for which, directories := range map[string][2]string{
				"the published specification permit-api.json": {good, specs(t, spec, pdp)},
				"the published specification pdp.json":        {good, specs(t, api, spec)},
				"the pinned specification pdp.json":           {specs(t, api, spec), good},
			} {
				code, report, failure := compared(t, directories[0], directories[1])
				if code != 2 || report != "" {
					t.Errorf("%s: exit code %d, want 2; it reported %q", which, code, report)
				}
				if !strings.Contains(failure, which) || !strings.Contains(failure, test.want) {
					t.Errorf("the error is %q, want it to say %q and %q", failure, which, test.want)
				}
			}
		})
	}
	t.Run("a missing file", func(t *testing.T) {
		t.Parallel()
		if code, _, failure := compared(t, specs(t, api, pdp), t.TempDir()); code != 2 {
			t.Errorf("exit code %d, want 2: %s", code, failure)
		}
	})
	t.Run("a pinned path that is missing", func(t *testing.T) {
		t.Parallel()
		code, _, failure := compared(t, specs(t, api, api), specs(t, api, pdp))
		if code != 2 || !strings.Contains(failure, `no path "/allowed"`) {
			t.Errorf("exit code %d, want 2: %s", code, failure)
		}
	})
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("the disk is full") }

func TestDriftCommandLine(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"drift"}, {"drift", "a"}, {"other", "a", "b"}} {
		var out, errs bytes.Buffer
		if code := driftCommand(args, &out, &errs); code != 2 ||
			!strings.Contains(errs.String(), "usage") {
			t.Errorf("%q: exit code %d, want 2 and the usage, got %q", args, code, errs.String())
		}
	}
	pdp := specification(thePDP(), "")
	args := []string{
		"drift", specs(t, specification(get("/a", "a", ""), ""), pdp),
		specs(t, specification(get("/a", "b", ""), ""), pdp),
	}
	var errs bytes.Buffer
	if code := driftCommand(args, brokenWriter{}, &errs); code != 2 {
		t.Errorf("exit code %d for a report that was not written, want 2", code)
	}
}

// TestHostileNamesInAReport has operation ids and paths that would be more than text in an issue.
func TestHostileNamesInAReport(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct{ text, want string }{
		"a mention":             {"@octocat", "?octocat"},
		"an issue":              {"o/r#1", "o/r?1"},
		"a link":                {"[x](https://x.test)", "?x??https?//x.test?"},
		"HTML":                  {"<img src=x>", "?img?src?x?"},
		"the end of the span":   {"`` @octocat", "????octocat"},
		"a new line":            {`a\n\n# b\r\n`, "a????b??"},
		"a workflow command":    {`\n::error::x`, "???error??x"},
		"letters of a language": {"é\\u202e\xff", "???"},
		"a long name":           {strings.Repeat("a", 201), strings.Repeat("a", 200) + "..."},
		"a name of the limit":   {strings.Repeat("a", 200), strings.Repeat("a", 200)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pdp := specification(thePDP(), "")
			pinned := specs(t, specification(get("/a", "a", ""), ""), pdp)
			published := specs(t, specification(
				get("/a", "a", "")+", "+get("/"+test.text, test.text, ""), ""), pdp)
			code, report, failure := compared(t, pinned, published)
			want := "\n- `" + test.want + "`: `GET /" + test.want + "`\n"
			if name == "a long name" {
				// The slash of the path counts too.
				want = "\n- `" + test.want + "`: `GET /" + test.want[1:] + "`\n"
			}
			if name == "a name of the limit" {
				want = "\n- `" + test.want + "`: `GET /" + test.want[1:] + "...`\n"
			}
			if code != 1 || !strings.Contains(report, want) {
				t.Errorf("exit code %d; the report does not have %q: %s%s",
					code, want, report, failure)
			}
		})
	}
}

func TestAReportIsBounded(t *testing.T) {
	t.Parallel()
	const (
		count = 5000
		// GitHub takes 65,536 characters, and the script writes some lines before the report.
		limit = 65_000
	)
	paths := []string{get("/a", "a", "")}
	for i := range count {
		name := fmt.Sprintf("%s%04d", strings.Repeat("a", 150), i)
		paths = append(paths, get("/"+name, name, ""))
	}
	pdp := specification(thePDP(), "")
	// The PDP comes last, and its heading is there however much came before.
	code, report, failure := compared(t,
		specs(t, specification(paths[0], ""), pdp),
		specs(t, specification(strings.Join(paths, ", "), ""),
			specification(get("/other", "other", ""), "")))
	if code != 1 || len(report) > limit {
		t.Fatalf("exit code %d, want 1, and %d bytes: %s", code, len(report), failure)
	}
	listed := strings.Count(report, "\n- `")
	want := fmt.Sprintf("%d more operations are left out", count+4-listed)
	if listed < 100 || !strings.Contains(report, want) {
		t.Errorf("%d operations are listed, and the report does not say %q", listed, want)
	}
	for _, heading := range []string{"Added: 5000", "`pdp.json`", "Removed: 4"} {
		if !strings.Contains(report, heading) {
			t.Errorf("the report does not have %q", heading)
		}
	}
}
