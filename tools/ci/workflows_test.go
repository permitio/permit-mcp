package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type step struct {
	Uses     string            `yaml:"uses"`
	Run      string            `yaml:"run"`
	If       string            `yaml:"if"`
	With     map[string]any    `yaml:"with"`
	Env      map[string]string `yaml:"env"`
	Continue any               `yaml:"continue-on-error"`
}

type job struct {
	RunsOn      string    `yaml:"runs-on"`
	Timeout     int       `yaml:"timeout-minutes"`
	Permissions yaml.Node `yaml:"permissions"`
	If          string    `yaml:"if"`
	Needs       yaml.Node `yaml:"needs"`
	Continue    any       `yaml:"continue-on-error"`
	Steps       []step    `yaml:"steps"`
}

type workflow struct {
	On          map[string]any    `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Concurrency map[string]string `yaml:"concurrency"`
	Defaults    struct {
		Run struct {
			Shell string `yaml:"shell"`
		} `yaml:"run"`
	} `yaml:"defaults"`
	Jobs map[string]job `yaml:"jobs"`
}

func readYAML(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), path))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func workflows(t *testing.T) map[string]workflow {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot(t), ".github", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]workflow{}
	for _, path := range paths {
		var w workflow
		readYAML(t, filepath.Join(".github", "workflows", filepath.Base(path)), &w)
		found[filepath.Base(path)] = w
	}
	if len(found) == 0 {
		t.Fatal("no workflow found")
	}
	return found
}

func TestCINeedsEveryJob(t *testing.T) {
	ci := workflows(t)["ci.yml"]
	aggregate := ci.Jobs["ci"]
	var needs, want []string
	if err := aggregate.Needs.Decode(&needs); err != nil {
		t.Fatal(err)
	}
	for id := range ci.Jobs {
		// notify runs after CI.
		if id != "ci" && id != "notify" {
			want = append(want, id)
		}
	}
	slices.Sort(needs)
	slices.Sort(want)
	if !slices.Equal(needs, want) {
		t.Errorf("CI needs %v, want every other job: %v", needs, want)
	}
	if aggregate.If != "always()" {
		t.Errorf("CI runs if %q, want always(): a skipped required check passes", aggregate.If)
	}
	expected := aggregate.Steps[len(aggregate.Steps)-1].Env["EXPECTED_JOBS"]
	if expected != strconv.Itoa(len(want)) {
		t.Errorf("EXPECTED_JOBS is %s, want %d", expected, len(want))
	}
}

func TestCIRunsOnEveryPullRequest(t *testing.T) {
	trigger, ok := workflows(t)["ci.yml"].On["pull_request"]
	if !ok || trigger != nil {
		t.Errorf("ci.yml has the pull_request trigger %v, want one without a filter", trigger)
	}
}

// TestV1WeeklyRuns keeps what v1-weekly.yml relies on: GitHub starts a workflow on release/v1 only
// while main has one of the same name that workflow_dispatch can start.
func TestV1WeeklyRuns(t *testing.T) {
	found := workflows(t)
	var commands strings.Builder
	for _, s := range found["v1-weekly.yml"].Jobs["start"].Steps {
		commands.WriteString(s.Run + "\n")
	}
	// release/v1 uses the group security-report, so a shared one would make the runs wait.
	if got := found["security.yml"].Concurrency["group"]; !strings.HasSuffix(
		got,
		"-${{ github.ref }}",
	) {
		t.Errorf("security.yml has the concurrency group %q, which does not name its branch", got)
	}
	for _, name := range []string{"ci.yml", "security.yml"} {
		if !strings.Contains(commands.String(), "gh workflow run "+name) {
			t.Errorf("v1-weekly.yml does not start %s", name)
		}
		if _, ok := found[name].On["workflow_dispatch"]; !ok {
			t.Errorf("%s has no workflow_dispatch trigger", name)
		}
	}
}

func TestWorkflowRules(t *testing.T) {
	pinned := regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)
	for name, w := range workflows(t) {
		if w.Permissions == nil || len(w.Permissions) > 0 {
			t.Errorf("%s: the workflow's permissions are %v, want {}", name, w.Permissions)
		}
		if w.Concurrency["group"] == "" {
			t.Errorf("%s: no concurrency group", name)
		}
		if want := "bash --noprofile --norc -euo pipefail {0}"; w.Defaults.Run.Shell != want {
			t.Errorf("%s: the default shell is %q, want %q", name, w.Defaults.Run.Shell, want)
		}
		for _, trigger := range []string{"pull_request_target", "workflow_run", "issue_comment"} {
			if _, ok := w.On[trigger]; ok {
				t.Errorf("%s: runs on %s, which gives pull request code secrets", name, trigger)
			}
		}
		// The required check waits for the jobs of ci.yml only.
		if _, ok := w.On["pull_request"]; ok && name != "ci.yml" {
			t.Errorf("%s: runs on pull_request; add its jobs to ci.yml", name)
		}
		for id, j := range w.Jobs {
			if j.Continue != nil {
				t.Errorf("%s: %s has continue-on-error, which hides its failure", name, id)
			}
			if j.RunsOn != "ubuntu-24.04" || j.Timeout == 0 || j.Permissions.IsZero() {
				t.Errorf("%s: %s needs runs-on ubuntu-24.04, timeout-minutes and permissions",
					name, id)
			}
			if strings.Contains(j.If, "always()") &&
				!slices.Contains([]string{"ci", "notify"}, id) {
				t.Errorf("%s: %s runs if always(); use !cancelled()", name, id)
			}
			for _, s := range j.Steps {
				if s.Continue != nil && name == "ci.yml" {
					t.Errorf("%s: a step of %s has continue-on-error", name, id)
				}
				if s.Uses != "" && !pinned.MatchString(s.Uses) {
					t.Errorf("%s: %s uses %s, which is not pinned to a commit", name, id, s.Uses)
				}
				if strings.HasPrefix(s.Uses, "actions/checkout@") &&
					s.With["persist-credentials"] != false {
					t.Errorf("%s: %s checks out with persisted credentials", name, id)
				}
				if strings.Contains(s.Run, "${{") {
					t.Errorf("%s: %s has an expression in run; pass it through env", name, id)
				}
			}
		}
	}
}

func TestDependabot(t *testing.T) {
	type update struct {
		Ecosystem string `yaml:"package-ecosystem"`
		Directory string `yaml:"directory"`
		Target    string `yaml:"target-branch"`
		Cooldown  struct {
			Days    int      `yaml:"default-days"`
			Exclude []string `yaml:"exclude"`
		} `yaml:"cooldown"`
		Ignore []struct {
			Name  string   `yaml:"dependency-name"`
			Types []string `yaml:"update-types"`
		} `yaml:"ignore"`
	}
	var config struct {
		Updates []update `yaml:"updates"`
	}
	readYAML(t, ".github/dependabot.yml", &config)
	var got []string
	for _, u := range config.Updates {
		got = append(got, strings.TrimSpace(u.Target+" "+u.Ecosystem+" "+u.Directory))
		if u.Cooldown.Days < 7 {
			t.Errorf("%s in %s waits less than 7 days for a release", u.Ecosystem, u.Directory)
		}
		for _, name := range u.Cooldown.Exclude {
			if !strings.HasPrefix(name, "permitio/actions") {
				t.Errorf("%s waits for no release of %s, which is not ours", u.Ecosystem, name)
			}
		}
		// GitHub rejects a pull request of Dependabot that changes npm files under .github.
		if u.Ecosystem == "npm" &&
			strings.HasPrefix(strings.TrimPrefix(u.Directory, "/"), ".github") {
			t.Errorf("npm updates %s, where GitHub accepts no change of Dependabot", u.Directory)
		}
		for _, i := range u.Ignore {
			// Dependabot reads the current version from rev, and a commit has no major version.
			if u.Ecosystem == "pre-commit" && len(i.Types) > 0 {
				t.Errorf("pre-commit ignores %s by update-types, which has no effect; use versions",
					i.Name)
			}
		}
	}
	want := []string{
		"github-actions /", "gomod /", "gomod /tools", "npm /", "pre-commit /",
		"release/v1 github-actions /", "release/v1 npm /",
		"release/v1 pre-commit /", "release/v1 uv /",
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("Dependabot updates %q, want %q", got, want)
	}
}

// TestPnpmVersion keeps the pnpm that CI installs and the one that package.json asks for the same.
func TestPnpmVersion(t *testing.T) {
	lock, err := os.ReadFile(filepath.Join(repoRoot(t), "tools", "binaries.lock"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(repoRoot(t), "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`\[pnpm\]\nversion = (\S+)`).FindSubmatch(lock)
	if match == nil || !strings.Contains(string(manifest), `"pnpm@`+string(match[1])+`"`) {
		t.Errorf("tools/binaries.lock has pnpm %s, which package.json does not name", match)
	}
}
