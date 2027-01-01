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
	ID       string            `yaml:"id"`
	Uses     string            `yaml:"uses"`
	Run      string            `yaml:"run"`
	If       string            `yaml:"if"`
	With     map[string]any    `yaml:"with"`
	Env      map[string]string `yaml:"env"`
	Continue any               `yaml:"continue-on-error"`
}

type job struct {
	RunsOn      string            `yaml:"runs-on"`
	Environment string            `yaml:"environment"`
	Timeout     int               `yaml:"timeout-minutes"`
	Permissions yaml.Node         `yaml:"permissions"`
	If          string            `yaml:"if"`
	Needs       yaml.Node         `yaml:"needs"`
	Continue    any               `yaml:"continue-on-error"`
	Steps       []step            `yaml:"steps"`
	Outputs     map[string]string `yaml:"outputs"`
	Env         map[string]string `yaml:"env"`
	Strategy    struct {
		Matrix struct {
			Include []map[string]string `yaml:"include"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
}

// runners returns the runners that a job runs on: the one it names, or those of its matrix.
func (j job) runners() []string {
	if j.RunsOn != "${{ matrix.runner }}" {
		return []string{j.RunsOn}
	}
	runners := make([]string, 0, len(j.Strategy.Matrix.Include))
	for _, entry := range j.Strategy.Matrix.Include {
		runners = append(runners, entry["runner"])
	}
	return runners
}

type workflow struct {
	On          map[string]any    `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Concurrency map[string]string `yaml:"concurrency"`
	Env         map[string]string `yaml:"env"`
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

// releaseJobs are the jobs of a tag, in the order in which they run.
var releaseJobs = []string{
	"release-check", "release-build", "release-image", "release-publish", "release-verify",
}

func TestCINeedsEveryJob(t *testing.T) {
	ci := workflows(t)["ci.yml"]
	aggregate := ci.Jobs["ci"]
	var needs, want []string
	if err := aggregate.Needs.Decode(&needs); err != nil {
		t.Fatal(err)
	}
	for id := range ci.Jobs {
		// The jobs that publish, and those that post how it ended, run after CI.
		if id != "ci" && id != "image-publish" && !strings.HasPrefix(id, "notify") &&
			!slices.Contains(releaseJobs, id) {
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
		// A signature names the workflow that is called, so a caller in any repository could sign
		// its own image as this one.
		if _, ok := w.On["workflow_call"]; ok {
			t.Errorf("%s: other repositories can call it, and sign with its identity", name)
		}
		// The required check waits for the jobs of ci.yml only.
		if _, ok := w.On["pull_request"]; ok && name != "ci.yml" {
			t.Errorf("%s: runs on pull_request; add its jobs to ci.yml", name)
		}
		for id, j := range w.Jobs {
			if j.Continue != nil {
				t.Errorf("%s: %s has continue-on-error, which hides its failure", name, id)
			}
			runners := j.runners()
			if len(runners) == 0 || slices.ContainsFunc(runners, func(r string) bool {
				return r != "ubuntu-24.04" && r != "ubuntu-24.04-arm"
			}) || j.Timeout == 0 || j.Permissions.IsZero() {
				t.Errorf("%s: %s needs runs-on ubuntu-24.04 or ubuntu-24.04-arm, timeout-minutes"+
					" and permissions", name, id)
			}
			if strings.Contains(j.If, "always()") &&
				!slices.Contains([]string{"ci", "notify", "notify-release"}, id) {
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

// TestEvaluation keeps the key of the evaluation behind the rule of its environment, and the
// report of a run that somebody cancels.
func TestEvaluation(t *testing.T) {
	jobs, reports := 0, 0
	for name, w := range workflows(t) {
		for id, j := range w.Jobs {
			keyed := false
			for _, s := range j.Steps {
				for _, value := range s.Env {
					keyed = keyed || strings.Contains(value, "secrets.EVAL_ANTHROPIC_API_KEY")
				}
				if s.With["path"] == "eval-report.json" {
					reports++
					if s.If != "${{ always() }}" {
						t.Errorf("%s: %s keeps the report only if %q", name, id, s.If)
					}
				}
			}
			if keyed {
				jobs++
				if j.Environment != "evaluation" {
					t.Errorf("%s: %s has the key in the environment %q", name, id, j.Environment)
				}
			}
		}
	}
	if jobs != 1 || reports != 1 {
		t.Errorf("%d jobs have the key, and %d steps keep the report", jobs, reports)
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
		for _, i := range u.Ignore {
			// Dependabot reads the current version from rev, and a commit has no major version.
			if u.Ecosystem == "pre-commit" && len(i.Types) > 0 {
				t.Errorf("pre-commit ignores %s by update-types, which has no effect; use versions",
					i.Name)
			}
		}
	}
	want := []string{
		"docker /", "github-actions /", "gomod /", "gomod /tools", "npm /tools/conformance",
		"pre-commit /", "release/v1 github-actions /", "release/v1 pre-commit /", "release/v1 uv /",
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("Dependabot updates %q, want %q", got, want)
	}
}

// TestImageJobs keeps that the image is checked on a runner of each architecture, that only a push
// to main publishes it without a reviewer, after CI passed, and that nothing is signed in
// Sigstore's public log before IMAGE_REPOSITORY says where the image goes.
func TestImageJobs(t *testing.T) {
	found := workflows(t)
	image := found["ci.yml"].Jobs["image"]
	runners := image.runners()
	slices.Sort(runners)
	if !slices.Equal(runners, []string{"ubuntu-24.04", "ubuntu-24.04-arm"}) {
		t.Errorf("the image is checked on %v, want a runner of each architecture", runners)
	}
	if !slices.ContainsFunc(image.Steps, func(s step) bool {
		return s.Run == `.github/scripts/image.sh check "$PLATFORM"` &&
			s.Env["PLATFORM"] == "linux/${{ matrix.arch }}"
	}) {
		t.Error("no step of the image job checks the image for the platform of its runner")
	}

	// A publish that times out counts as cancelled, not as failed.
	notify := found["ci.yml"].Jobs["notify"].If
	if !strings.Contains(
		notify, `!contains(fromJSON('["success", "skipped"]'), needs.image-publish.result)`,
	) {
		t.Errorf("notify runs if %q, which misses a publish that did not succeed", notify)
	}

	publish := found["ci.yml"].Jobs["image-publish"]
	var needs string
	if err := publish.Needs.Decode(&needs); err != nil || needs != "ci" {
		t.Errorf("image-publish needs %q, want ci: %v", needs, err)
	}
	// The image of a tag is that of release-image, which waits for a reviewer.
	want := "!cancelled() && needs.ci.result == 'success' && github.event_name == 'push' && " +
		"github.ref == 'refs/heads/main' && needs.ci.outputs.image-repository != ''"
	if publish.If != want {
		t.Errorf("image-publish runs if %q, want %q", publish.If, want)
	}
}

// TestImageRepository keeps that only a reviewed change of ci.yml decides whether images are
// published, and where. Whoever can push can set a variable of the repository.
func TestImageRepository(t *testing.T) {
	const name = "IMAGE_REPOSITORY"
	ci := workflows(t)["ci.yml"]
	to, set := ci.Env[name]
	if !set || to != "" && to != "ghcr.io/permitio/permit-mcp" {
		t.Errorf("ci.yml publishes images to %q", to)
	}
	if got := ci.Jobs["ci"].Outputs["image-repository"]; got != "${{ env."+name+" }}" {
		t.Errorf("the job ci says that images go to %q", got)
	}
	for id, j := range ci.Jobs {
		if _, set = j.Env[name]; set {
			t.Errorf("%s sets %s itself", id, name)
		}
		for _, s := range j.Steps {
			if _, set = s.Env[name]; set {
				t.Errorf("a step of %s sets %s itself", id, name)
			}
		}
	}
}

// TestRegistryLogin keeps that only the two jobs that publish the image sign in to a registry:
// right before they do, to GitHub's registry and to no host that a variable names, and with the
// token of the job, which no command line shows.
// TestReleaseJobs keeps which jobs may push.
func TestRegistryLogin(t *testing.T) {
	const publish = `.github/scripts/image.sh publish "$IMAGE_REPOSITORY"`
	login := regexp.MustCompile(`(?i)\blogin\b|\.docker\b|DOCKER_AUTH_CONFIG`)
	var logins []string
	for name, w := range workflows(t) {
		for id, j := range w.Jobs {
			for i, s := range j.Steps {
				signedIn := i > 0 && login.MatchString(j.Steps[i-1].Run)
				if strings.Contains(s.Run, publish) && !signedIn {
					t.Errorf("%s: %s publishes without signing in right before", name, id)
				}
				if !login.MatchString(s.Run + s.Uses) {
					continue
				}
				logins = append(logins, name+" "+id)
				if i+1 == len(j.Steps) || j.Steps[i+1].Run != publish {
					t.Errorf("%s: %s signs in, but not to publish the image", name, id)
				}
				if want := `docker login ghcr.io --username "$GITHUB_ACTOR" --password-stdin ` +
					`<<<"$REGISTRY_TOKEN"`; s.Run != want {
					t.Errorf("%s: %s signs in with %q, want %q", name, id, s.Run+s.Uses, want)
				}
				if len(s.Env) != 1 || s.Env["REGISTRY_TOKEN"] != "${{ github.token }}" {
					t.Errorf("%s: %s signs in with the variables %v", name, id, s.Env)
				}
			}
		}
	}
	slices.Sort(logins)
	want := []string{"ci.yml image-publish", "ci.yml release-image"}
	if !slices.Equal(logins, want) {
		t.Errorf("%v sign in to a registry, want %v", logins, want)
	}
	scripts, err := filepath.Glob(filepath.Join(repoRoot(t), ".github", "scripts", "*.sh"))
	if err != nil || len(scripts) == 0 {
		t.Fatalf("no script found: %v", err)
	}
	for _, script := range scripts {
		if regexp.MustCompile(`\blogin\b`).MatchString(read(t, script)) {
			t.Errorf("%s signs in to a registry, which no condition of a step holds back", script)
		}
	}
}

// TestReleaseImageIsPublic keeps that release-image ends with a check that anyone can pull the
// image: a new package can be private, and a published release cannot be taken back.
func TestReleaseImageIsPublic(t *testing.T) {
	const want = `.github/scripts/release-verify.sh image "$GITHUB_REF_NAME" "$IMAGE_REPOSITORY"`
	steps := workflows(t)["ci.yml"].Jobs["release-image"].Steps
	if last := steps[len(steps)-1]; last.Run != want || last.If != "" {
		t.Errorf("release-image ends with %q if %q, want %q", last.Run, last.If, want)
	}
}

// TestReleaseJobs keeps that each job of a release runs only after the one before it succeeded, so
// that nothing is public before a reviewer of the environment release approved release-image, and
// that only the jobs that need a right have it.
func TestReleaseJobs(t *testing.T) {
	ci := workflows(t)["ci.yml"]
	before := "ci"
	for _, id := range releaseJobs {
		j, ok := ci.Jobs[id]
		if !ok {
			t.Fatalf("ci.yml has no job %s", id)
		}
		var needs []string
		if j.Needs.Kind == yaml.ScalarNode {
			needs = []string{j.Needs.Value}
		} else if err := j.Needs.Decode(&needs); err != nil {
			t.Fatal(err)
		}
		wantNeeds := []string{before}
		if id == "release-publish" {
			wantNeeds = []string{"release-build", before} // it reads the output of release-build
		}
		if !slices.Equal(needs, wantNeeds) {
			t.Errorf("%s needs %q, want %q", id, needs, wantNeeds)
		}
		// Without a status function, a job is skipped when one far before it was, as the review of
		// new dependencies is for a tag. With !cancelled(), only the result here holds it back.
		want := "!cancelled() && needs." + before + ".result == 'success'"
		if before == "ci" {
			want += " && github.event_name == 'push' && startsWith(github.ref, 'refs/tags/v2.')"
		}
		if j.If != want {
			t.Errorf("%s runs if %q, want %q", id, j.If, want)
		}
		if environment := map[string]string{"release-image": "release"}[id]; j.Environment !=
			environment {
			t.Errorf("%s has the environment %q, want %q", id, j.Environment, environment)
		}
		for _, s := range j.Steps {
			// The scripts that call gh, which does nothing in a job without a token.
			calls := regexp.MustCompile(`release-check\.sh|release-verify\.sh "|` +
				`release-publish\.sh publish`)
			if _, has := s.Env["GH_TOKEN"]; has != calls.MatchString(s.Run) {
				t.Errorf("%s: a step has GH_TOKEN: %t: %q", id, has, s.Run)
			}
		}
		before = id
	}
	// Any job of a run can replace its artifacts, and none the output of another job.
	built, published := ci.Jobs["release-build"], ci.Jobs["release-publish"]
	if !slices.ContainsFunc(built.Steps, func(s step) bool {
		return s.ID != "" && strings.Contains(s.Run, "release-build.sh") &&
			built.Outputs["checksums"] == "${{ steps."+s.ID+".outputs.checksums }}"
	}) || published.Env["BUILT_CHECKSUMS"] != "${{ needs.release-build.outputs.checksums }}" {
		t.Error("release-publish does not get the hash of what release-build made")
	}
	// The provenance is of the files that were checked, and there before anything is public.
	step := func(part string) int {
		return slices.IndexFunc(published.Steps, func(s step) bool {
			return strings.Contains(s.Uses+" "+s.Run, part)
		})
	}
	signs, attests := step("release-publish.sh sign "), step("actions/attest@")
	if signs < 0 || attests < signs || step("release-publish.sh publish ") < attests ||
		published.Steps[attests].With["subject-checksums"] != "dist/checksums.txt" {
		t.Error("release-publish does not sign, attest and publish in this order")
	}
	// Without always(), the alert would be skipped together with the jobs after a failure.
	if got := ci.Jobs["notify-release"].If; got != "always() && github.event_name == 'push' && "+
		"startsWith(github.ref, 'refs/tags/v2.') && needs.release-verify.result != 'success'" {
		t.Errorf("notify-release runs if %q, which misses a release that did not succeed", got)
	}

	// An identity token signs as this repository, contents: write makes and changes a release, and
	// packages: write pushes, moves and deletes the images of every version.
	want := map[string][]string{
		"packages":     {"ci.yml image-publish", "ci.yml release-image"},
		"id-token":     {"ci.yml image-publish", "ci.yml release-image", "ci.yml release-publish"},
		"contents":     {"ci.yml release-publish", "docs-refresh.yml propose"},
		"attestations": {"ci.yml release-publish"},
	}
	got := map[string][]string{}
	for name, w := range workflows(t) {
		for id, j := range w.Jobs {
			var permissions map[string]string
			if err := j.Permissions.Decode(&permissions); err != nil {
				t.Fatalf("%s: %s: %v", name, id, err)
			}
			for permission := range want {
				if permissions[permission] == "write" {
					got[permission] = append(got[permission], name+" "+id)
				}
			}
			if j.Environment == "release" && id != "release-image" {
				t.Errorf("%s: %s waits for an approval of its own", name, id)
			}
		}
	}
	for permission, jobs := range want {
		slices.Sort(got[permission])
		if !slices.Equal(got[permission], jobs) {
			t.Errorf("%s: write is for %q, want %q", permission, got[permission], jobs)
		}
	}
}

// TestImagePins keeps every image that builds or runs the server's image pinned by digest.
func TestImagePins(t *testing.T) {
	pinned := regexp.MustCompile(`@sha256:[0-9a-f]{64}(\s|$)`)
	images := map[string]*regexp.Regexp{
		"Dockerfile":               regexp.MustCompile(`(?m)^FROM .*$`),
		".github/scripts/image.sh": regexp.MustCompile(`(?m)^[a-z_]+_image=.*$`),
	}
	for path, line := range images {
		data, err := os.ReadFile(filepath.Join(repoRoot(t), path))
		if err != nil {
			t.Fatal(err)
		}
		found := line.FindAllString(string(data), -1)
		if len(found) == 0 {
			t.Errorf("%s names no image", path)
		}
		for _, image := range found {
			if !pinned.MatchString(image) {
				t.Errorf("%s: %q is not pinned by digest", path, image)
			}
		}
	}
}

// TestPnpmProject keeps the pnpm that CI installs the one that the project of the conformance suite
// asks for, and that the project installs no release younger than 7 days and runs no script of a
// package.
func TestPnpmProject(t *testing.T) {
	root := repoRoot(t)
	match := regexp.MustCompile(`\[pnpm\]\nversion = (\S+)`).
		FindStringSubmatch(read(t, filepath.Join(root, "tools", "binaries.lock")))
	if match == nil {
		t.Fatal("tools/binaries.lock has no pnpm")
	}
	project := filepath.Join(root, "tools", "conformance")
	manifest := read(t, filepath.Join(project, "package.json"))
	if !strings.Contains(manifest, `"pnpm@`+match[1]+`"`) {
		t.Errorf("tools/binaries.lock has pnpm %s, which package.json does not name", match[1])
	}
	var settings struct {
		MinimumReleaseAge int  `yaml:"minimumReleaseAge"`
		IgnoreScripts     bool `yaml:"ignoreScripts"`
	}
	workspace := read(t, filepath.Join(project, "pnpm-workspace.yaml"))
	if err := yaml.Unmarshal([]byte(workspace), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.MinimumReleaseAge < 7*24*60 || !settings.IgnoreScripts {
		t.Errorf("pnpm-workspace.yaml has the settings %+v", settings)
	}
}
