package ci

import (
	"strings"
	"testing"
)

// TestVersionsApart keeps 1.x and 2.x apart. GitHub reads the workflows of a tag, and those of a
// release, at the commit of the tag, so these are all that a tag on main can start:
//   - a push of a tag starts ci.yml alone, and only for v2.*, as a push trigger that names
//     branches alone ignores tags, and one that names nothing takes every tag;
//   - no workflow starts when a release or a tag is made. 1.x publishes to PyPI on a release.
func TestVersionsApart(t *testing.T) {
	for name, w := range workflows(t) {
		for _, event := range []string{"release", "create", "registry_package", "deployment"} {
			if _, ok := w.On[event]; ok {
				t.Errorf("%s starts on %s, whatever the version", name, event)
			}
		}
		push, ok := w.On["push"]
		if !ok {
			continue
		}
		filter, _ := push.(map[string]any)
		if filter["branches"] == nil && filter["tags"] == nil {
			t.Errorf("%s starts on a push of every tag", name)
		}
		if _, ok := filter["tags-ignore"]; ok {
			t.Errorf("%s starts on a push of every tag but some", name)
		}
		tags, _ := filter["tags"].([]any)
		if name != "ci.yml" && len(tags) > 0 {
			t.Errorf("%s starts on the tags %v; ci.yml does the releases", name, tags)
		}
		if name == "ci.yml" && len(tags) == 0 {
			t.Error("ci.yml starts on no tag, so nothing releases one")
		}
		for _, tag := range tags {
			if pattern, _ := tag.(string); !strings.HasPrefix(pattern, "v2.") {
				t.Errorf("%s starts on the tags %v, which are not of 2.x alone", name, tag)
			}
		}
	}
	if _, ok := workflows(t)["release.yml"]; ok {
		t.Error("main has a release.yml: that is the workflow with which 1.x publishes to PyPI")
	}
}
