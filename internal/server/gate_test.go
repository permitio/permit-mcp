package server_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/server"
)

// answer is what a response of the server says.
type answer struct {
	ID    int64 `json:"id"`
	Error *struct {
		Code int64 `json:"code"`
		Data struct {
			Supported []string `json:"supported"`
			Requested string   `json:"requested"`
		} `json:"data"`
	} `json:"error"`
	Result struct {
		ProtocolVersion   string   `json:"protocolVersion"`
		SupportedVersions []string `json:"supportedVersions"`
		CacheScope        string   `json:"cacheScope"`
	} `json:"result"`
}

func parse(res response) (parsed answer) {
	_ = json.Unmarshal([]byte(res.body), &parsed)
	return parsed
}

func (a answer) code() int64 {
	if a.Error == nil {
		return 0
	}
	return a.Error.Code
}

func base64Name(name string) string {
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(name)) + "?="
}

// TestHeadersMatchTheBody sends headers that say another call than the body does. The tool is the
// one that the body names, and no request with a header that says otherwise is served.
func TestHeadersMatchTheBody(t *testing.T) {
	named := func(version string, values ...string) http.Header {
		header := versioned(version)
		header.Del("Mcp-Name")
		for _, value := range values {
			header.Add("Mcp-Name", value)
		}
		return header
	}
	of := func(version string, methods ...string) http.Header {
		header := versioned(version)
		header["Mcp-Method"] = methods
		return header
	}
	tests := []struct {
		name    string
		version string
		header  http.Header
		body    string // a call of the tool when it is empty
		refused bool
	}{
		{name: "no Mcp-Name", version: legacy, header: named(legacy)},
		{name: "the name", version: legacy, header: named(legacy, "planted")},
		{name: "the name in Base64", version: legacy, header: named(legacy, base64Name("planted"))},
		{name: "another name", version: legacy, header: named(legacy, "other"), refused: true},
		{
			name:    "another name in Base64",
			version: legacy,
			header:  named(legacy, base64Name("other")),
			refused: true,
		},
		{
			name:    "the name in broken Base64",
			version: legacy,
			header:  named(legacy, "=?base64?cGxhbnRlZA==%?="),
			refused: true,
		},
		{
			name:    "two names",
			version: legacy,
			header:  named(legacy, "planted", "other"),
			refused: true,
		},
		{name: "another method", version: legacy, header: of(legacy, "tools/list"), refused: true},
		{
			name:    "two methods",
			version: legacy,
			header:  of(legacy, "tools/call", "tools/list"),
			refused: true,
		},
		{
			name:    "a name for what has none",
			version: legacy,
			header:  named(legacy, "other"),
			body:    ping,
		},
		{
			name:    "another resource",
			version: legacy,
			header:  named(legacy, "planted:b"),
			body: `{"jsonrpc":"2.0","id":1,"method":"resources/read",` +
				`"params":{"uri":"planted:a"}}`,
			refused: true,
		},
		{name: "the name", version: latest, header: named(latest, "planted")},
		{name: "the name in Base64", version: latest, header: named(latest, base64Name("planted"))},
		{name: "another name", version: latest, header: named(latest, "other"), refused: true},
		{name: "no Mcp-Name", version: latest, header: named(latest), refused: true},
		{name: "another method", version: latest, header: of(latest, "tools/list"), refused: true},
	}
	for _, tt := range tests {
		t.Run(tt.version+" "+tt.name, func(t *testing.T) {
			body, runs := call(tt.version), int64(1)
			if tt.body != "" {
				body, runs = tt.body, 0
			}
			s, ran := planted()
			res := send(t, listen(t, s, server.HTTPConfig{}),
				request{header: tt.header, body: body})
			if tt.refused {
				if got := parse(res); res.status != 400 || got.ID != 1 ||
					got.code() != mcp.CodeHeaderMismatch || ran.Load() != 0 ||
					res.header.Get("Content-Type") != "application/json" {
					t.Errorf("status %d, %d runs: %s", res.status, ran.Load(), res.body)
				}
			} else if res.status != 200 || ran.Load() != runs {
				t.Errorf("status %d, %d runs: %s", res.status, ran.Load(), res.body)
			}
		})
	}
}

// nested returns a ping with so many objects and arrays inside one another. It is one itself.
func nested(levels int) string {
	return `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"_meta":{"planted":` +
		strings.Repeat("[", levels-3) + strings.Repeat("]", levels-3) + `}}}`
}

// TestNesting checks how deeply a body may be nested. The SDK takes longer for every level, and a
// caller could keep it busy with bodies of many.
func TestNesting(t *testing.T) {
	s, _ := planted()
	base := listen(t, s, server.HTTPConfig{})
	inText := `"params":{"_meta":{"planted":"\"` + strings.Repeat("[{", 100) + `"}},`
	for name, tt := range map[string]struct {
		body   string
		status int
	}{
		"as deep as it may be": {nested(32), http.StatusOK},
		"one level more":       {nested(33), http.StatusBadRequest},
		"brackets in a text":   {strings.Replace(ping, `"id"`, inText+`"id"`, 1), http.StatusOK},
		"many side by side": {
			strings.Replace(nested(4), "[]", "[[]"+strings.Repeat(",[],{}", 100)+"]", 1),
			http.StatusOK,
		},
	} {
		got := send(t, base, request{header: versioned(legacy), body: tt.body})
		// The body would have two values if a request that is refused were served after all.
		if got.status != tt.status || !json.Valid([]byte(got.body)) {
			t.Errorf("%s: status %d, want %d: %s", name, got.status, tt.status, got.body)
		}
	}
}

// TestVersions checks that only the two versions are served, and that no request is served as the
// version that the SDK assumes when a client names none.
func TestVersions(t *testing.T) {
	batch := "[" + call(legacy) + "," + call(legacy) + "]"
	// The SDK reads the names of fields in their own case, so this is a call and no initialize.
	disguised := strings.Replace(call(legacy), `"method":`, `"Method":"initialize","method":`, 1)
	tests := []struct {
		name     string
		versions []string
		body     string
		status   int
		code     int64
		answered string // the version that initialize answers
	}{
		{name: "none", status: 400, code: mcp.CodeUnsupportedProtocolVersion},
		{
			name:   "none, disguised as initialize",
			body:   disguised,
			status: 400,
			code:   mcp.CodeUnsupportedProtocolVersion,
		},
		{name: "2024-11-05", versions: []string{"2024-11-05"}},
		{name: "2025-03-26", versions: []string{"2025-03-26"}},
		{name: "2025-06-18", versions: []string{"2025-06-18"}},
		{name: "a later one", versions: []string{"2027-01-01"}},
		{name: "nonsense", versions: []string{"latest"}},
		{name: "empty", versions: []string{""}},
		{name: "two", versions: []string{legacy, "2025-03-26"}},
		{name: "a batch without a version", body: batch},
		{name: "a batch of 2025-03-26", versions: []string{"2025-03-26"}, body: batch},
		{name: "a batch of " + legacy, versions: []string{legacy}, body: batch, status: 400},
		{name: "a batch of " + latest, versions: []string{latest}, body: batch, status: 400},
		{name: "an initialize in a batch", body: "[" + initialize(legacy) + "]"},
		{
			name: "an initialize without an id",
			body: strings.Replace(initialize(legacy), `"id":1,`, "", 1),
		},
		{
			name:     "an initialize of a later version",
			versions: []string{"2027-01-01"},
			body: strings.Replace(initialize("2027-01-01"), `"params":{`,
				`"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2027-01-01"},`, 1),
		},
		{name: "initialize", body: initialize(legacy), status: 200, answered: legacy},
		{
			name:     "initialize of 2025-06-18",
			body:     initialize("2025-06-18"),
			status:   200,
			answered: legacy,
		},
		{
			name:     "initialize of 2025-03-26",
			body:     initialize("2025-03-26"),
			status:   200,
			answered: legacy,
		},
		{name: "initialize of " + latest, body: initialize(latest), status: 200, answered: legacy},
		{name: "garbage", body: "{", code: mcp.CodeUnsupportedProtocolVersion},
		{
			name:     "initialize of 2025-06-18 that says so in its header",
			versions: []string{"2025-06-18"},
			body:     initialize("2025-06-18"),
			status:   200,
			answered: legacy,
		},
		{
			name:     "initialize of 2024-11-05 that says so in its header",
			versions: []string{"2024-11-05"},
			body:     initialize("2024-11-05"),
			status:   200,
			answered: legacy,
		},
		{
			name:     "initialize of " + latest + " that says so in its header",
			versions: []string{latest},
			body:     initialize(latest),
			status:   200,
			answered: legacy,
		},
		{
			name:     "a call and more",
			versions: []string{legacy},
			body:     call(legacy) + "more",
			status:   400,
			code:     jsonrpc.CodeParseError,
		},
		{
			name:     "two calls",
			versions: []string{legacy},
			body:     call(legacy) + call(legacy),
			status:   400,
			code:     jsonrpc.CodeParseError,
		},
		{
			name:     "an answer, although the server asked nothing",
			versions: []string{legacy},
			body:     `{"jsonrpc":"2.0","id":1,"result":{}}`,
			status:   202,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, ran := planted()
			header := http.Header{"Mcp-Protocol-Version": tt.versions}
			if tt.body == "" {
				tt.body = call(legacy)
			}
			if tt.status == 0 {
				tt.status, tt.code = 400, mcp.CodeUnsupportedProtocolVersion
			}
			res := send(
				t,
				listen(t, s, server.HTTPConfig{}),
				request{header: header, body: tt.body},
			)
			got := parse(res)
			if res.status != tt.status || (tt.code != 0 && got.code() != tt.code) ||
				got.Result.ProtocolVersion != tt.answered || ran.Load() != 0 {
				t.Errorf("status %d, %d runs: %s", res.status, ran.Load(), res.body)
			}
			if got.code() == mcp.CodeUnsupportedProtocolVersion &&
				(!slices.Equal(got.Error.Data.Supported, []string{latest, legacy}) ||
					got.Error.Data.Requested != strings.Join(tt.versions, ", ")) {
				t.Errorf("the error has the data %+v", got.Error.Data)
			}
		})
	}
}

// TestListenIsRefused checks that a client cannot hold a stream open to be told of changes, which
// would keep its connection, and a shutdown, for as long as it likes.
func TestListenIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := planted()
		running := serve(t, newHTTPServer(t, s, server.HTTPConfig{}))
		header := versioned(latest)
		header.Set("Mcp-Method", "subscriptions/listen")
		header.Del("Mcp-Name")
		begun := time.Now()
		res := running.send(t, request{
			header: header,
			body: `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":` +
				`{"notifications":{"toolsListChanged":true},"_meta":` +
				`{"io.modelcontextprotocol/protocolVersion":"` + latest + `",` +
				`"io.modelcontextprotocol/clientCapabilities":{}}}}`,
		})
		if waited := time.Since(begun); waited != 0 || !strings.Contains(res.body, "-32601") {
			t.Errorf("after %s, status %d: %s", waited, res.status, res.body)
		}
	})
}

// TestDiscover checks what server/discover answers.
func TestDiscover(t *testing.T) {
	s, _ := planted()
	header := versioned(latest)
	header.Set("Mcp-Method", "server/discover")
	header.Del("Mcp-Name")
	body := strings.Replace(call(latest), `"tools/call"`, `"server/discover"`, 1)
	got := parse(send(t, listen(t, s, server.HTTPConfig{}), request{header: header, body: body}))
	if !slices.Equal(got.Result.SupportedVersions, []string{latest, legacy}) ||
		got.Result.CacheScope != "private" {
		t.Errorf("got %+v", got)
	}
}

// TestTheLatestVersionHasNoInitialize sends initialize as a request of 2026-07-28, which removed it
// and says that a method that does not exist gets 404.
func TestTheLatestVersionHasNoInitialize(t *testing.T) {
	s, _ := planted()
	header := versioned(latest)
	header.Set("Mcp-Method", "initialize")
	header.Del("Mcp-Name")
	body := strings.Replace(call(latest), `"tools/call"`, `"initialize"`, 1)
	res := send(t, listen(t, s, server.HTTPConfig{}), request{header: header, body: body})
	if res.status != http.StatusNotFound || parse(res).code() != jsonrpc.CodeMethodNotFound {
		t.Errorf("status %d: %s", res.status, res.body)
	}
}

func TestBodyLimit(t *testing.T) {
	body := call(legacy)
	tests := []struct {
		name   string
		limit  int64
		body   string
		status int
		runs   int64
	}{
		{name: "at the limit", limit: int64(len(body)), body: body, status: 200, runs: 1},
		{name: "over the limit", limit: int64(len(body)) - 1, body: body, status: 413},
		{
			name: "at the default", body: body + strings.Repeat(" ", 64<<10-len(body)),
			status: 200, runs: 1,
		},
		{
			name: "over the default", body: body + strings.Repeat(" ", 64<<10-len(body)+1),
			status: 413,
		},
		// The SDK stops at 4 MiB unless it is told the limit.
		{
			name:   "a limit above the SDK's",
			limit:  6 << 20,
			body:   body + strings.Repeat(" ", 5<<20),
			status: 200,
			runs:   1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, ran := planted()
			base := listen(t, s, server.HTTPConfig{MaxRequestBodyBytes: tt.limit})
			res := send(t, base, request{header: versioned(legacy), body: tt.body})
			if res.status != tt.status || ran.Load() != tt.runs {
				t.Errorf("status %d and %d runs, want %d and %d", res.status, ran.Load(),
					tt.status, tt.runs)
			}
		})
	}
}

// TestProgress checks that the response is a stream only for a call that asks for its progress,
// and that the progress reaches the client.
func TestProgress(t *testing.T) {
	for _, version := range []string{latest, legacy} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newServer()
				mcp.AddTool(s.Server, &mcp.Tool{Name: "planted"}, func(
					ctx context.Context, req *mcp.CallToolRequest, _ struct{},
				) (*mcp.CallToolResult, any, error) {
					progress := req.Params.GetProgressToken()
					if progress == nil {
						return &mcp.CallToolResult{}, nil, nil
					}
					return &mcp.CallToolResult{}, nil, req.Session.NotifyProgress(ctx,
						&mcp.ProgressNotificationParams{ProgressToken: progress, Progress: 1})
				})
				running := serve(t, newHTTPServer(t, s, server.HTTPConfig{}))
				told := make(chan float64, 1)
				client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"},
					&mcp.ClientOptions{ProgressNotificationHandler: func(
						_ context.Context, req *mcp.ProgressNotificationClientRequest,
					) {
						told <- req.Params.Progress
					}})
				types := make(chan string, 20)
				session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
					Endpoint: publicURL,
					HTTPClient: &http.Client{
						Transport: recordTypes{next: running.client.Transport, types: types},
					},
					// Only the responses to the calls are recorded.
					DisableStandaloneSSE: true,
				}, &mcp.ClientSessionOptions{ProtocolVersion: version})
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if closeErr := session.Close(); closeErr != nil {
						t.Error(closeErr)
					}
				}()
				for len(types) > 0 {
					<-types
				}

				params := &mcp.CallToolParams{Name: "planted"}
				result, err := session.CallTool(t.Context(), params)
				if err != nil || result.IsError {
					t.Fatal(result, err)
				}
				if got := <-types; got != "application/json" {
					t.Errorf("a call without a progress token is answered as %s", got)
				}

				params.SetProgressToken("p")
				result, err = session.CallTool(t.Context(), params)
				if err != nil || result.IsError {
					t.Fatal(result, err)
				}
				if got := <-types; got != "text/event-stream" {
					t.Errorf("a call with a progress token is answered as %s", got)
				}
				synctest.Wait()
				select {
				case <-told:
				default:
					t.Error("the client was not told of the progress")
				}
			})
		})
	}
}

// TestAStreamHasOneAnswer checks that nothing follows the answer to a call in its stream.
func TestAStreamHasOneAnswer(t *testing.T) {
	s, ran := planted()
	res := send(t, listen(t, s, server.HTTPConfig{}),
		request{header: versioned(legacy), body: tracked()})
	if ran.Load() != 1 || strings.Count(res.body, "data:") != 1 ||
		!strings.HasSuffix(res.body, "}\n\n") {
		t.Errorf("status %d, %d runs: %q", res.status, ran.Load(), res.body)
	}
}

// recordTypes sends the token and records the Content-Type of each response.
type recordTypes struct {
	next  http.RoundTripper
	types chan<- string
}

func (r recordTypes) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", token)
	res, err := r.next.RoundTrip(req)
	if err == nil {
		r.types <- res.Header.Get("Content-Type")
	}
	return res, err
}
