package ci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// needs is the needs of a job, one name or a list.
type needs []string

func (n *needs) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		*n = needs{value.Value}
		return nil
	}
	return value.Decode((*[]string)(n))
}

type slackStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
	With map[string]string `yaml:"with"`
}

type slackJob struct {
	Needs   needs             `yaml:"needs"`
	Outputs map[string]string `yaml:"outputs"`
	Steps   []slackStep       `yaml:"steps"`
}

// slackPost is a job that posts to Slack: the step that runs the action, and the last step.
type slackPost struct {
	job        slackJob
	jobs       map[string]slackJob
	post, last slackStep
}

// slackPosts returns the jobs that post to Slack, by the names of their workflow and job.
func slackPosts(t *testing.T) map[string]slackPost {
	t.Helper()
	posts := map[string]slackPost{}
	for name := range workflows(t) {
		var w struct {
			Jobs map[string]slackJob `yaml:"jobs"`
		}
		readYAML(t, filepath.Join(".github", "workflows", name), &w)
		for id, j := range w.Jobs {
			for _, s := range j.Steps {
				if !strings.HasPrefix(s.Uses, "permitio/actions/slack-notify@") {
					continue
				}
				key := name + " " + id
				if _, ok := posts[key]; ok {
					t.Errorf("%s posts two messages, which these tests do not expect", key)
				}
				posts[key] = slackPost{j, w.Jobs, s, j.Steps[len(j.Steps)-1]}
			}
		}
	}
	return posts
}

// TestSlackLastSteps runs the last step of each job that posts to Slack, with a stand-in for curl.
func TestSlackLastSteps(t *testing.T) {
	const (
		rnd      = "PERMITIO_RND_SLACK_WEBHOOK_URL"
		security = "PERMITIO_SECURITY_ALERTS_SLACK_WEBHOOK_URL"
		webhook  = "https://hooks.slack.com/services/T000/B000/"
		link     = " <https://github.com/permitio/permit-mcp/actions/runs/42|View the run>"
	)
	want := map[string]struct{ secret, status, text string }{
		"ci.yml notify": {
			rnd, "always()", ":red_circle: permitio/permit-mcp: a push to main did not pass. " +
				"CI ended with cancelled, the image with skipped.",
		},
		"ci.yml notify-release": {
			rnd, "always()", ":red_circle: permitio/permit-mcp: a release of 2.x did not " +
				"finish. CI ended with cancelled, publishing with failure, the check after it " +
				"with skipped.",
		},
		"docs-refresh.yml notify": {
			rnd, "always()", ":red_circle: permitio/permit-mcp: the weekly refresh of the docs " +
				"did not pass.",
		},
		"docs-refresh.yml notify-branch": {
			rnd, "always()", ":information_source: permitio/permit-mcp: the branch " +
				"ci/docs-refresh has a new copy of the docs and needs a pull request.",
		},
		"security.yml notify": {
			security, "always()", ":rotating_light: permitio/permit-mcp: the security scan of " +
				"main has no report.",
		},
		"spec-drift.yml compare": {
			rnd, "failure()", ":rotating_light: permitio/permit-mcp: the weekly comparison of " +
				"the API specifications did not complete.",
		},
		"v1-weekly.yml start": {
			rnd, "failure()", ":rotating_light: permitio/permit-mcp: the weekly runs of " +
				"release/v1 did not start.",
		},
	}
	posts := slackPosts(t)
	if len(posts) != len(want) {
		t.Errorf("%d jobs post to Slack, want %d", len(posts), len(want))
	}
	stubs := t.TempDir()
	write(t, filepath.Join(stubs, "curl"), `#!/usr/bin/env bash
printf '%s\n' "$*" >"$OUT/args"
while (($# > 0)); do
  [[ $1 != --config ]] || cat "$2" >"$OUT/config"
  shift
done
cat >"$OUT/body"
exit "$EXIT"
`, 0o700)
	for name, w := range want {
		p, ok := posts[name]
		if !ok {
			t.Errorf("%s does not post to Slack", name)
			continue
		}
		if p.post.ID != "post" || p.last.If != w.status+" && steps.post.outputs.outcome == ''" {
			t.Errorf("%s: the last step runs if %q, after the step %q", name, p.last.If, p.post.ID)
		}
		if got := p.post.With["webhook-url"]; got != "${{ secrets."+w.secret+" }}" {
			t.Errorf("%s posts to %s, want %s", name, got, w.secret)
		}
		for _, exit := range []string{"0", "22"} {
			t.Run(name+", curl exits "+exit, func(t *testing.T) {
				out := t.TempDir()
				env := []string{
					"PATH=" + stubs + ":" + os.Getenv("PATH"), "OUT=" + out, "EXIT=" + exit,
				}
				values := strings.NewReplacer(
					"${{ github.repository }}", "permitio/permit-mcp", "${{ github.run_id }}", "42",
					"${{ github.server_url }}", "https://github.com",
					"${{ needs.ci.result }}", "cancelled",
					"${{ needs.image-publish.result }}", "skipped",
					"${{ needs.release-publish.result }}", "failure",
					"${{ needs.release-verify.result }}", "skipped",
					"${{ secrets."+w.secret+" }}", webhook+w.secret,
				)
				for key, value := range p.last.Env {
					env = append(env, key+"="+values.Replace(value))
				}
				got := run(t, out, env, "bash", "--noprofile", "--norc", "-euo", "pipefail",
					"-c", p.last.Run)
				if failed := got.code != 0; failed != (exit != "0") || got.output != "" {
					t.Errorf("exit code %d and output %q", got.code, got.output)
				}
				var body map[string]string
				if err := json.Unmarshal([]byte(read(t, filepath.Join(out, "body"))),
					&body); err != nil {
					t.Fatal(err)
				}
				if len(body) != 1 || body["text"] != w.text+link {
					t.Errorf("curl posts %q, want the text %q", body, w.text+link)
				}
				config := read(t, filepath.Join(out, "config"))
				if config != "url = \""+webhook+w.secret+"\"\n" {
					t.Errorf("curl reads the config %q", config)
				}
				args := read(t, filepath.Join(out, "args"))
				if strings.Contains(args, webhook) || !strings.Contains(args, "--fail ") {
					t.Errorf("curl gets the arguments %q", args)
				}
			})
		}
	}
}

// TestSlackMessages checks what actionlint does not read: each config is JSON, and names only jobs,
// steps and outputs that the job can read. An unknown one would cost the message.
func TestSlackMessages(t *testing.T) {
	placeholder := regexp.MustCompile(`\{(needs|steps)\.([\w-]+)\.(?:outputs\.)?([\w-]+)\}`)
	webhook := regexp.MustCompile(`secrets\.\w*WEBHOOK\w*`)
	posts := slackPosts(t)
	perFile := map[string]int{}
	for name := range posts {
		file, _, _ := strings.Cut(name, " ")
		perFile[file]++
	}
	for name, p := range posts {
		var config struct {
			Parts []struct {
				Job  string `json:"job"`
				Step string `json:"step"`
			} `json:"parts"`
		}
		text := p.post.With["config"]
		if err := json.Unmarshal([]byte(text), &config); err != nil {
			t.Errorf("%s: the config is not JSON: %v", name, err)
		}
		var steps, reported []string
		for _, s := range p.job.Steps {
			steps = append(steps, s.ID)
		}
		for _, part := range config.Parts {
			if part.Job != "" {
				reported = append(reported, part.Job)
			}
			if part.Step != "" && !slices.Contains(steps, part.Step) {
				t.Errorf("%s: a part names the step %s, which the job does not have", name,
					part.Step)
			}
		}
		// The message checks names no part: it has a line for each job that did not pass.
		if len(config.Parts) > 0 && !slices.Equal(reported, p.job.Needs) {
			t.Errorf("%s: the parts report %q, and the job needs %q", name, reported, p.job.Needs)
		}
		for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
			_, set := p.jobs[m[2]].Outputs[m[3]]
			if known := slices.Contains(steps, m[2]); m[1] == "steps" && !known ||
				m[1] == "needs" && (!set || !slices.Contains(p.job.Needs, m[2])) {
				t.Errorf("%s: %s names nothing that the job can read", name, m[0])
			}
		}
		if dryRun, ok := p.post.With["dry-run"]; ok {
			t.Errorf("%s has dry-run: %s, so it posts nothing", name, dryRun)
		}
		// The webhook goes to the two steps of each job that posts, and to nothing else.
		file, _, _ := strings.Cut(name, " ")
		found := webhook.FindAllString(
			read(t, filepath.Join(repoRoot(t), ".github", "workflows", file)), -1)
		if got := p.post.With["webhook-url"]; len(found) != 2*perFile[file] ||
			p.last.Env["WEBHOOK"] != got {
			t.Errorf("%s: %q reach other steps than the two that post", name, found)
		}
	}
}
