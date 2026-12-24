package permitapi

import (
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// FuzzNewRequest builds a request from any two segments and any query. The request has to stay
// with the server of the client, under its path, with each segment as one level of the path.
func FuzzNewRequest(f *testing.F) {
	for _, seed := range [][4]string{
		{"v2", "projects", "page", "1"},
		{"a/b", "../..", "a&b=c", "d#e"},
		{"//evil.test", "@evil.test", "", ""},
		{"?x=1", "#part", "q", " "},
		{"%2e%2e", "%2F", ";", "+"},
		{`\..\`, "\x00\r\n", "\x00", "\r\n"},
		{"..", "a", "k", "v"},
		{".", "", "k", "v"},
		{"templates", "", "k", "v"},
		{"", "a", "k", "v"},
		{"ü", ":@!$&'()*+,;=", "ü", "%zz"},
	} {
		f.Add(seed[0], seed[1], seed[2], seed[3])
	}
	// One base URL has a path and the other none, so that a segment directly follows the host.
	bases := map[string]string{
		"https://api.permit.test:8443": "",
		"http://localhost:7766/base/":  "/base",
	}
	clients := map[string]*Client{}
	for base := range bases {
		client, err := New(base, source{}, &http.Client{})
		if err != nil {
			f.Fatal(err)
		}
		clients[base] = client
	}
	f.Fuzz(func(t *testing.T, first, second, key, value string) {
		segments := []string{first, second}
		query := url.Values{key: {value}}
		// An empty segment at the end is the slash that some paths end in.
		refused := first == "" || slices.ContainsFunc(segments, func(s string) bool {
			return s == "." || s == ".." || strings.Contains(s, "/")
		})
		for base, client := range clients {
			req, err := client.newRequest(t.Context(), http.MethodGet, segments, query, nil)
			if refused {
				if !errors.Is(err, ErrSegment) {
					t.Errorf("the segments %q gave %v", segments, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("the segments %q: %v", segments, err)
			}
			checkRequest(t, req, base, bases[base], segments, query)
		}
	})
}

func checkRequest(
	t *testing.T,
	req *http.Request,
	base, basePath string,
	segments []string,
	query url.Values,
) {
	t.Helper()
	want, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	got := req.URL
	if got.Scheme != want.Scheme || got.Host != want.Host || req.Host != want.Host ||
		got.User != nil || got.Opaque != "" || got.Fragment != "" {
		t.Errorf("the request of %q goes to %s, not to %s", segments, got, base)
	}
	rest, under := strings.CutPrefix(got.EscapedPath(), basePath+"/")
	if !under {
		t.Fatalf("the path %s is not under %s/", got.EscapedPath(), basePath)
	}
	parts := strings.Split(rest, "/")
	if len(parts) != len(segments) {
		t.Fatalf("the segments %q gave the path %s", segments, got.EscapedPath())
	}
	for i, part := range parts {
		if part == "." || part == ".." {
			t.Errorf("the path %s has a dot segment", got.EscapedPath())
		}
		if segment, err := url.PathUnescape(part); err != nil || segment != segments[i] {
			t.Errorf("the segment %q arrives as %q, %v", segments[i], segment, err)
		}
	}
	if sent := got.Query(); !reflect.DeepEqual(sent, query) {
		t.Errorf("the query %v arrives as %v", query, sent)
	}
	// RequestURI is what is written on the first line of the request.
	if line := got.RequestURI(); strings.ContainsAny(line, " \r\n\x00#") {
		t.Errorf("the request line has %q", line)
	}
}
