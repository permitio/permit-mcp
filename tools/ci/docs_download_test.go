package ci

import (
	"encoding/pem"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// docsSite is a stand-in for the published docs. It redirects a path with a capital to the same one
// without, as the site does.
type docsSite struct {
	// sitemap has {site} for the address of the site.
	sitemap string
	// answers has the paths that do not answer with a page.
	answers map[string]http.HandlerFunc

	mu    sync.Mutex
	asked map[string]int
}

//nolint:gosec // G705 and G710: the script reads the answers, and no browser does.
func (s *docsSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.asked == nil {
		s.asked = map[string]int{}
	}
	s.asked[r.URL.Path]++
	s.mu.Unlock()
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	switch lower := strings.ToLower(r.URL.Path); {
	case s.answers[r.URL.Path] != nil:
		s.answers[r.URL.Path](w, r)
	case r.URL.Path == "/sitemap.xml":
		_, _ = w.Write([]byte(strings.ReplaceAll(s.sitemap, "{site}", scheme+r.Host)))
	case r.URL.Path != lower:
		http.Redirect(w, r, lower, http.StatusMovedPermanently)
	default:
		_, _ = w.Write([]byte("the page " + lower))
	}
}

// times returns how often the site was asked for a path.
func (s *docsSite) times(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked[path]
}

// sitemapOf returns a sitemap with these addresses, on one line as the site writes it.
func sitemapOf(addresses ...string) string {
	var urls strings.Builder
	for _, address := range addresses {
		urls.WriteString("<url><loc>" + address + "</loc><priority>0.5</priority></url>")
	}
	return `<?xml version="1.0" encoding="UTF-8"?><urlset>` + urls.String() + "</urlset>"
}

// failing answers with an error the first times, and then with a page.
func failing(times int) http.HandlerFunc {
	var mu sync.Mutex
	return func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if times--; times >= 0 {
			http.Error(w, "an error", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("at last"))
	}
}

// downloadDocs runs the script on a site, with a stand-in for sleep.
func downloadDocs(t *testing.T, site, folder string, env ...string) (result, stubs) {
	t.Helper()
	s := newStubs(t)
	s.write("sleep", sleepStub)
	script := filepath.Join(repoRoot(t), ".github", "scripts", "docs-download.sh")
	return run(t, t.TempDir(), s.env(append([]string{"DOCS_URL=" + site}, env...)...),
		script, folder), s
}

// files returns the content of every file in a folder, by its path there.
func files(t *testing.T, folder string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(folder, path)
		found[name] = read(t, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestDocsDownload(t *testing.T) {
	t.Parallel()
	site := &docsSite{
		sitemap: sitemapOf("{site}/b/", "{site}/", "{site}/a/c.d/", "{site}/a/",
			"{site}/SDK/CI-CD/", "{site}/a-b/", "{site}/b/"),
		answers: map[string]http.HandlerFunc{"/b/": failing(2)},
	}
	server := httptest.NewServer(site)
	defer server.Close()
	folder := filepath.Join(t.TempDir(), "a new", "folder")
	before := time.Now().UTC().Format(time.DateOnly)
	// In this time zone it is always the next day.
	got, _ := downloadDocs(t, server.URL, folder, "MIN_PAGES=6", "TZ=XXX-24", "LC_ALL=en_US.UTF-8")
	after := time.Now().UTC().Format(time.DateOnly)
	got.want(t, 0, "")
	left := files(t, folder)
	if date := left["date"]; date != before+"\n" && date != after+"\n" {
		t.Errorf("the date is %q, want %s", date, after)
	}
	delete(left, "date")
	want := map[string]string{
		"paths":                "/\n/SDK/CI-CD/\n/a-b/\n/a/\n/a/c.d/\n/b/\n",
		"pages/index.html":     "the page /",
		"pages/SDK/CI-CD.html": "the page /sdk/ci-cd/",
		"pages/a-b.html":       "the page /a-b/",
		"pages/a.html":         "the page /a/",
		"pages/a/c.d.html":     "the page /a/c.d/",
		"pages/b.html":         "at last",
	}
	if !maps.Equal(left, want) {
		t.Errorf("the script left\n%q\nwant\n%q", left, want)
	}
}

func TestDocsDownloadFails(t *testing.T) {
	const (
		missing = "these are missing: "
		address = "has an address that is no page of {site}"
	)
	answer := func(path string, handler http.HandlerFunc) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{path: handler}
	}
	cutOff := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("the start of a page"))
	}
	tooLarge := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "20000001")
		_, _ = w.Write(make([]byte, 20000001))
	}
	whole := sitemapOf("{site}/a/", "{site}/b/")
	for name, test := range map[string]struct {
		sitemap string
		answers map[string]http.HandlerFunc
		env     []string
		// output is a part of what the script itself says.
		output string
	}{
		"a page that always fails": {
			sitemap: whole, answers: answer("/a/", failing(99)), output: missing + "{site}/a/ \n",
		},
		"more pages that always fail": {
			sitemap: sitemapOf("{site}/a/", "{site}/b/", "{site}/c/"),
			answers: map[string]http.HandlerFunc{"/a/": failing(99), "/c/": failing(99)},
			output:  missing + "{site}/a/ {site}/c/ \n",
		},
		"a page that is cut off": {
			sitemap: whole, answers: answer("/b/", cutOff), output: missing + "{site}/b/ \n",
		},
		"a page that is too large": {
			sitemap: whole, answers: answer("/b/", tooLarge), output: missing + "{site}/b/ \n",
		},
		"a redirect to another page": {
			sitemap: whole,
			answers: answer("/b/", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/::error::planted", http.StatusFound)
			}),
			output: missing + "{site}/b/ \n",
		},
		"no sitemap": {
			answers: answer("/sitemap.xml", http.NotFound),
			output:  missing + "{site}/sitemap.xml \n",
		},
		"a sitemap that is cut off": {
			sitemap: strings.TrimSuffix(whole, "</urlset>"), output: "the sitemap is cut off",
		},
		"too few pages": {
			// The same page twice is one page.
			sitemap: sitemapOf("{site}/a/", "{site}/b/", "{site}/b/"), env: []string{"MIN_PAGES=3"},
			output: "the sitemap has 2 pages, and not at least 3",
		},
		"too few pages for the real site": {
			sitemap: whole, env: []string{"MIN_PAGES="},
			output: "the sitemap has 2 pages, and not at least 600",
		},
		"a least number that is none": {
			sitemap: whole, env: []string{"MIN_PAGES=many"}, output: "and not at least many",
		},
		"another host": {
			sitemap: sitemapOf("{site}/a/", "https://docs.example/::error::planted/"),
			output:  address,
		},
		"a host that begins the same": {
			sitemap: sitemapOf("{site}/a/", "{site}.example/a/"), output: address,
		},
		"no host":          {sitemap: sitemapOf("{site}/a/", "/b/"), output: address},
		"an empty address": {sitemap: sitemapOf("{site}/a/", "\n{site}/b/"), output: address},
		"above the folder": {sitemap: sitemapOf("{site}/a/", "{site}/../../b/"), output: address},
		"above and back": {
			sitemap: sitemapOf("{site}/a/", "{site}/b/../../c/"), output: address,
		},
		"a hidden file":      {sitemap: sitemapOf("{site}/a/", "{site}/.b/"), output: address},
		"no slash at an end": {sitemap: sitemapOf("{site}/a/", "{site}/b"), output: address},
		"two slashes":        {sitemap: sitemapOf("{site}/a/", "{site}//b/"), output: address},
		"a space":            {sitemap: sitemapOf("{site}/a/", "{site}/b c/"), output: address},
		"a quote":            {sitemap: sitemapOf("{site}/a/", `{site}/b"/`), output: address},
		"another alphabet":   {sitemap: sitemapOf("{site}/a/", "{site}/é/"), output: address},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			site := &docsSite{sitemap: test.sitemap, answers: test.answers}
			server := httptest.NewServer(site)
			defer server.Close()
			folder := t.TempDir()
			env := append([]string{"MIN_PAGES=2", "LC_ALL=en_US.UTF-8"}, test.env...)
			got, _ := downloadDocs(t, server.URL, folder, env...)
			got.want(t, 2, "::error title=Docs download::The download did not complete: ")
			outside := unguarded(got.output)
			output := strings.ReplaceAll(test.output, "{site}", server.URL)
			if !strings.Contains(outside, output) || strings.Contains(outside, "planted") {
				t.Errorf("the script does not say %q, or shows a planted text outside the block"+
					" of guard.sh:\n%s", output, got.output)
			}
			// What the block shows is the reason.
			if name == "another host" || name == "a redirect to another page" {
				got.want(t, 2, "/::error::planted")
			}
			if left := files(t, folder); len(left) != 0 {
				t.Errorf("the script left %q", left)
			}
		})
	}
}

// TestDocsDownloadTries: only a page that failed is tried again, three times in all, after a while.
func TestDocsDownloadTries(t *testing.T) {
	t.Parallel()
	site := &docsSite{
		sitemap: sitemapOf("{site}/a/", "{site}/b/"),
		answers: map[string]http.HandlerFunc{"/a/": failing(99)},
	}
	server := httptest.NewServer(site)
	defer server.Close()
	got, s := downloadDocs(t, server.URL, t.TempDir(), "MIN_PAGES=2")
	got.want(t, 2, "")
	if a, b := site.times("/a/"), site.times("/b/"); a != 3 || b != 1 {
		t.Errorf("asked %d times for the failing page, want 3, and %d for the other, want 1", a, b)
	}
	// One try for the sitemap, and three for the pages.
	want := regexp.MustCompile(`^sleep 0\nsleep 0\nsleep [1-9]\d*\nsleep [1-9]\d*\n$`)
	if calls := s.calls(); !want.MatchString(calls) {
		t.Errorf("the script waited\n%s\nwant %s", calls, want)
	}
}

// TestDocsDownloadAtOnce counts the connections that the pages come over. A connection has one
// request at a time, so a fifth means five pages at a time, or one that was not used again.
func TestDocsDownloadAtOnce(t *testing.T) {
	t.Parallel()
	const pages = 20
	var mu sync.Mutex
	connections := map[string]bool{}
	four := make(chan struct{})
	var full sync.Once
	page := func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		first := len(connections) == 0
		connections[r.RemoteAddr] = true
		if len(connections) == 4 {
			full.Do(func() { close(four) })
		}
		mu.Unlock()
		// curl waits for the first answer, which tells it whether one connection can have more
		// requests at a time. After it, no page is answered before four are asked for at once.
		if first {
			return
		}
		select {
		case <-four:
		case <-r.Context().Done():
		}
	}
	site := &docsSite{answers: map[string]http.HandlerFunc{}}
	var addresses []string
	for i := range pages {
		path := fmt.Sprintf("/%d/", i)
		addresses = append(addresses, "{site}"+path)
		site.answers[path] = page
	}
	site.sitemap = sitemapOf(addresses...)
	server := httptest.NewServer(site)
	defer server.Close()
	got, _ := downloadDocs(t, server.URL, t.TempDir(), fmt.Sprintf("MIN_PAGES=%d", pages))
	got.want(t, 0, "")
	mu.Lock()
	defer mu.Unlock()
	if len(connections) != 4 {
		t.Errorf("%d pages came over %d connections, want 4", pages, len(connections))
	}
}

// TestDocsDownloadOverHTTPS: a page of an https site is not asked for over plain HTTP.
func TestDocsDownloadOverHTTPS(t *testing.T) {
	t.Parallel()
	plain := &docsSite{}
	plainServer := httptest.NewServer(plain)
	defer plainServer.Close()
	site := &docsSite{
		sitemap: sitemapOf("{site}/a/", "{site}/b/"),
		answers: map[string]http.HandlerFunc{
			"/b/": func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, plainServer.URL+"/b/", http.StatusMovedPermanently)
			},
		},
	}
	server := httptest.NewTLSServer(site)
	defer server.Close()
	authority := filepath.Join(t.TempDir(), "authority.pem")
	write(t, authority, string(pem.EncodeToMemory(
		&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), 0o600)
	got, _ := downloadDocs(t, server.URL, t.TempDir(), "MIN_PAGES=2", "CURL_CA_BUNDLE="+authority)
	got.want(t, 2, "these are missing: "+server.URL+"/b/ \n")
	if n := plain.times("/b/"); n != 0 {
		t.Errorf("the page was asked for %d times over plain HTTP", n)
	}
}

// TestDocsDownloadAddress has a curl that reaches nothing, and so shows what the script asks for.
func TestDocsDownloadAddress(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	s.write("sleep", sleepStub)
	s.write("curl", "#!/usr/bin/env bash\necho ::error::planted >&2\nexit 7\n")
	script := filepath.Join(repoRoot(t), ".github", "scripts", "docs-download.sh")
	got := run(t, t.TempDir(), s.env(), script, t.TempDir())
	got.want(t, 2, "these are missing: https://docs.permit.io/sitemap.xml \n")
	got.want(t, 2, "\n::error::planted\n")
	if strings.Contains(unguarded(got.output), "planted") {
		t.Errorf("an error of curl is outside the block of guard.sh:\n%s", got.output)
	}
}

func TestDocsDownloadFolder(t *testing.T) {
	t.Parallel()
	site := &docsSite{sitemap: sitemapOf("{site}/a/")}
	server := httptest.NewServer(site)
	defer server.Close()

	full := t.TempDir()
	write(t, filepath.Join(full, ".mine"), "mine", 0o600)
	got, _ := downloadDocs(t, server.URL, full, "MIN_PAGES=1")
	got.want(t, 2, full+" is not empty")
	if left := files(t, full); !maps.Equal(left, map[string]string{".mine": "mine"}) {
		t.Errorf("the script left %q", left)
	}
	got, _ = downloadDocs(t, server.URL, filepath.Join(full, ".mine"), "MIN_PAGES=1")
	got.want(t, 2, "The download did not complete: ")
	if n := site.times("/sitemap.xml"); n != 0 {
		t.Errorf("the sitemap was asked for %d times, for no folder", n)
	}

	// These have the address of the stand-in too, so no mistake in the script asks the real site.
	script := filepath.Join(repoRoot(t), ".github", "scripts", "docs-download.sh")
	env := []string{"DOCS_URL=" + server.URL, "MIN_PAGES=1"}
	run(t, t.TempDir(), env, script).want(t, 2, "usage: docs-download.sh FOLDER")
	run(t, t.TempDir(), env, script, "a", "b").want(t, 2, "usage: docs-download.sh FOLDER")

	// Any command that fails has a line that says so.
	s := newStubs(t)
	s.write("sort", "#!/usr/bin/env bash\nexit 1\n")
	got = run(t, t.TempDir(), s.env(env...), script, t.TempDir())
	got.want(t, 2, "::error title=Docs download::The download did not complete: line ")
}

func TestDocsDownloadIsExecutable(t *testing.T) {
	info, err := os.Stat(filepath.Join(repoRoot(t), ".github", "scripts", "docs-download.sh"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("docs-download.sh is not executable: %v", err)
	}
}
