package permitapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// questionMarker is in every user, action, resource and tenant that the tests ask about. No error
// may hold it.
const questionMarker = "ASKED"

var document = Resource{Type: "doc-ASKED", Key: "1-ASKED", Tenant: "acme-ASKED"}

// pdpMethod is a method of a Decider with a question for it.
type pdpMethod struct {
	ask func(context.Context, *Decider) (any, error)
	// path and body are what the PDP has to receive.
	path, body string
	// answer is a full answer of the PDP, and want is what the method makes of it.
	answer string
	want   any
	// unclear are answers that are not exactly what the PDP answers to this question.
	unclear map[string]string
}

func pdpMethods() map[string]pdpMethod {
	// What the PDP sends along with a decision. It holds an "allow" of its own, which is not one.
	const besides = `"result": true, "query": {"user": {"key": "MARKER-of-an-answer",
		"attributes": {"salary": 1}}, "allow": false}, "debug": {"rbac": {"allow": false}}`
	const yes = `{"allow": true}`
	const grants = `[{"user": "dana", "tenant": "acme", "resource": "doc:1", "role": "editor"},
		{"user": "dana", "tenant": "acme", "resource": "folder:2", "role": "owner"}]`
	return map[string]pdpMethod{
		"Check": {
			ask: func(ctx context.Context, d *Decider) (any, error) {
				return d.Check(
					ctx,
					Question{User: "dana-ASKED", Action: "read-ASKED", Resource: document},
				)
			},
			path: "/allowed",
			body: `{"user":{"key":"dana-ASKED"},"action":"read-ASKED",` +
				`"resource":{"type":"doc-ASKED","key":"1-ASKED","tenant":"acme-ASKED"}}`,
			answer: `{"allow": true, ` + besides + `}`,
			want:   true,
			unclear: map[string]string{
				"no allow":            `{` + besides + `}`,
				"a null allow":        `{"allow": null, ` + besides + `}`,
				"an allow as text":    `{"allow": "true"}`,
				"an allow of 1":       `{"allow": 1}`,
				"an allow of text":    `{"allow": "` + answerMarker + `"}`,
				"an allow in another": `{"result": {"allow": true}}`,
				"an allow in a list":  `[{"allow": true}]`,
				"another case":        `{"ALLOW": true}`,
				"two that differ":     `{"allow": false, "allow": true}`,
				"two that agree":      `{"allow": true, "allow": true}`,
			},
		},
		"CheckBulk": {
			ask: func(ctx context.Context, d *Decider) (any, error) {
				return d.CheckBulk(ctx, []Question{
					{User: "dana-ASKED", Action: "read-ASKED", Resource: document},
					{User: "noam-ASKED", Action: "edit-ASKED", Resource: document},
					{
						User: "lee-ASKED", Action: "list-ASKED",
						Resource: Resource{Type: "doc-ASKED", Tenant: "acme-ASKED"},
					},
				})
			},
			path: "/allowed/bulk",
			body: `[{"user":{"key":"dana-ASKED"},"action":"read-ASKED",` +
				`"resource":{"type":"doc-ASKED","key":"1-ASKED","tenant":"acme-ASKED"}},` +
				`{"user":{"key":"noam-ASKED"},"action":"edit-ASKED",` +
				`"resource":{"type":"doc-ASKED","key":"1-ASKED","tenant":"acme-ASKED"}},` +
				`{"user":{"key":"lee-ASKED"},"action":"list-ASKED",` +
				`"resource":{"type":"doc-ASKED","tenant":"acme-ASKED"}}]`,
			// In any other order this is another list.
			answer: `{"allow": [{"allow": true, ` + besides + `}, {"allow": false, ` + besides +
				`}, {"allow": false}]}`,
			want: []bool{true, false, false},
			unclear: map[string]string{
				"one too few":        `{"allow": [` + yes + `, ` + yes + `]}`,
				"one too many":       `{"allow": [` + strings.Repeat(yes+`, `, 3) + yes + `]}`,
				"none":               `{"allow": []}`,
				"no list":            `{` + besides + `}`,
				"a null list":        `{"allow": null}`,
				"one for all":        yes,
				"one without allow":  `{"allow": [` + yes + `, {` + besides + `}, ` + yes + `]}`,
				"one with null":      `{"allow": [` + yes + `, {"allow": null}, ` + yes + `]}`,
				"one that is null":   `{"allow": [` + yes + `, null, ` + yes + `]}`,
				"one that is text":   `{"allow": [` + yes + `, {"allow": "true"}, ` + yes + `]}`,
				"only the booleans":  `{"allow": [true, true, true]}`,
				"the list by itself": `[` + yes + `, ` + yes + `, ` + yes + `]`,
			},
		},
		"WhoCan": {
			ask: func(ctx context.Context, d *Decider) (any, error) {
				return d.WhoCan(ctx, "read-ASKED", document)
			},
			path: "/authorized_users",
			body: `{"action":"read-ASKED",` +
				`"resource":{"type":"doc-ASKED","key":"1-ASKED","tenant":"acme-ASKED"}}`,
			answer: `{"resource": "doc:1", "tenant": "acme", ` + besides + `,
				"users": {"dana": ` + grants + `, "noam": []}}`,
			want: map[string][]RoleGrant{
				"dana": {
					{Role: "editor", Resource: "doc:1"},
					{Role: "owner", Resource: "folder:2"},
				},
				"noam": {},
			},
			unclear: map[string]string{
				"no users":             `{"resource": "doc:1", "tenant": "acme"}`,
				"null users":           `{"resource": "doc:1", "tenant": "acme", "users": null}`,
				"a list of users":      `{"users": ["` + answerMarker + `"]}`,
				"a user without list":  `{"users": {"dana": ` + grants + `, "noam": null}}`,
				"a user with text":     `{"users": {"dana": "` + answerMarker + `"}}`,
				"a user twice":         `{"users": {"dana": [], "dana": ` + grants + `}}`,
				"a null grant":         `{"users": {"dana": [null]}}`,
				"a grant without role": `{"users": {"dana": [{"resource": "doc:1"}]}}`,
				"a grant on nothing":   `{"users": {"dana": [{"role": "editor"}]}}`,
			},
		},
		"WhatCan": {
			ask: func(ctx context.Context, d *Decider) (any, error) {
				return d.WhatCan(ctx, "dana-ASKED", []string{"acme-ASKED", "beta-ASKED"})
			},
			path: "/user-permissions",
			body: `{"user":{"key":"dana-ASKED"},"tenants":["acme-ASKED","beta-ASKED"]}`,
			answer: `{
				"__tenant:acme": {"tenant": {"key": "acme", "attributes": {"plan": "gold"}},
					"permissions": ["doc:read", "doc:edit"], "roles": ["editor"]},
				"doc:1": {"tenant": {"key": "acme", "attributes": {}},
					"resource": {"type": "doc", "key": "1", "attributes": {"secret": true}},
					"permissions": ["doc:read"], "roles": null},
				"doc:2": {"tenant": null, "resource": null, "permissions": []}}`,
			want: map[string]Permissions{
				"__tenant:acme": {
					Tenant:      "acme",
					Permissions: []string{"doc:read", "doc:edit"},
					Roles:       []string{"editor"},
				},
				"doc:1": {Tenant: "acme", Permissions: []string{"doc:read"}},
				"doc:2": {Permissions: []string{}},
			},
			unclear: map[string]string{
				"another object":    `{"detail": "` + answerMarker + `"}`,
				"a null object":     `{"doc:1": null}`,
				"no permissions":    `{"doc:1": {"tenant": {"key": "acme"}, "roles": ["editor"]}}`,
				"null permissions":  `{"doc:1": {"permissions": null}}`,
				"a null permission": `{"doc:1": {"permissions": ["doc:read", null]}}`,
				"a null role":       `{"doc:1": {"permissions": ["doc:read"], "roles": [null]}}`,
				"one of two":        `{"doc:1": {"permissions": ["doc:read"]}, "doc:2": {}}`,
				"an object twice":   `{"doc:1": {"permissions": []}, "doc:1": {"permissions": []}}`,
			},
		},
	}
}

// pdpRequest is a request that the stand-in for the PDP received.
type pdpRequest struct {
	method, target, contentType, authorization, body string
	length                                           int64
}

// servePDP starts a stand-in for the PDP that answers with handler. It returns a Decider for it,
// and the requests that it received.
func servePDP(t *testing.T, handler http.HandlerFunc) (*Decider, <-chan pdpRequest) {
	t.Helper()
	received := make(chan pdpRequest, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		received <- pdpRequest{
			r.Method, r.RequestURI, r.Header.Get("Content-Type"), r.Header.Get("Authorization"),
			string(body), r.ContentLength,
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return newDecider(t, server), received
}

func newDecider(t *testing.T, server *httptest.Server) *Decider {
	t.Helper()
	client := server.Client() // A server in memory has no URL before this.
	pdp, err := NewPDP(server.URL, client)
	if err != nil {
		t.Fatal(err)
	}
	return &Decider{pdp: pdp, key: logging.NewSecret(tokenOf("environment"))}
}

func answeringWith(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// checkUndecided checks that a call gave no decision: the zero value with a PDPError, no text of
// which holds the key, the question or the answer.
func checkUndecided(t *testing.T, got any, err error) PDPError {
	t.Helper()
	if !reflect.ValueOf(got).IsZero() {
		t.Errorf("a decision came with the error: %v", got)
	}
	failed, ok := errors.AsType[*PDPError](err)
	if !ok {
		t.Fatalf("got %v, %v, want a PDPError", got, err)
	}
	if !strings.HasPrefix(err.Error(), "the PDP gave no decision: ") {
		t.Errorf("the error is %q", err)
	}
	for next := err; next != nil; next = errors.Unwrap(next) {
		checkText(t, next)
		text := fmt.Sprintf("%v %+v %#v", next, next, next)
		if strings.Contains(text, questionMarker) {
			t.Errorf("the error holds the question: %s", text)
		}
	}
	return *failed
}

func TestPDPAnswers(t *testing.T) {
	for name, method := range pdpMethods() {
		t.Run(name, func(t *testing.T) {
			decider, received := servePDP(t, answeringWith(http.StatusOK, method.answer))
			got, err := method.ask(t.Context(), decider)
			if err != nil || !reflect.DeepEqual(got, method.want) {
				t.Errorf("got %+v, %v, want %+v", got, err, method.want)
			}
			want := pdpRequest{
				http.MethodPost,
				method.path,
				"application/json",
				"Bearer " + tokenOf("environment"),
				method.body,
				int64(len(method.body)),
			}
			if sent := <-received; sent != want {
				t.Errorf("the PDP received %+v, want %+v", sent, want)
			}
		})
	}
}

func TestPDPDenies(t *testing.T) {
	// Names are matched exactly, so the second "allow" of the last one is no allow.
	for _, answer := range []string{
		`{"allow": false}`, `{"allow": false, "result": true}`, `{"allow": false, "ALLOW": true}`,
	} {
		decider, _ := servePDP(t, answeringWith(http.StatusOK, answer))
		allowed, err := decider.Check(t.Context(), Question{User: "dana", Action: "read"})
		if allowed || err != nil {
			t.Errorf("%s gave %t, %v, want a denial", answer, allowed, err)
		}
	}
}

// TestPDPKnowsNobody has answers that are empty and still say all: nobody can, and nothing.
func TestPDPKnowsNobody(t *testing.T) {
	decider, _ := servePDP(t, func(w http.ResponseWriter, r *http.Request) {
		answer := `{}`
		if r.URL.Path == "/authorized_users" {
			answer = `{"resource": "doc:1", "tenant": "acme", "users": {}}`
		}
		_, _ = io.WriteString(w, answer)
	})
	if users, err := decider.WhoCan(t.Context(), "read", document); len(users) != 0 || err != nil {
		t.Errorf("got the users %v, %v", users, err)
	}
	if objects, err := decider.WhatCan(t.Context(), "dana", nil); len(objects) != 0 || err != nil {
		t.Errorf("got the permissions %v, %v", objects, err)
	}
}

func TestWhatCanInEveryTenant(t *testing.T) {
	for _, tenants := range [][]string{nil, {}} {
		decider, received := servePDP(t, answeringWith(http.StatusOK, `{}`))
		if _, err := decider.WhatCan(t.Context(), "dana", tenants); err != nil {
			t.Error(err)
		}
		const want = `{"user":{"key":"dana"}}`
		if sent := <-received; sent.body != want {
			t.Errorf("the PDP received %s, want %s", sent.body, want)
		}
	}
}

func TestCheckBulkNeedsAQuestion(t *testing.T) {
	for _, questions := range [][]Question{nil, {}} {
		decider, received := servePDP(t, answeringWith(http.StatusOK, `{"allow": []}`))
		got, err := decider.CheckBulk(t.Context(), questions)
		checkUndecided(t, got, err)
		if len(received) > 0 {
			t.Errorf("the PDP received %+v", <-received)
		}
	}
}

// bodySchemas returns the schemas of what the PDP takes, by path, from the pinned specification.
// The PDP ignores a property that it does not know, and its schemas allow it. These do not.
func bodySchemas(t *testing.T) map[string]*jsonschema.Resolved {
	t.Helper()
	data, err := os.ReadFile("../catalog/pdp.json")
	if err != nil {
		t.Fatal(err)
	}
	var file catalog.File
	if err = json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	schemas := map[string]*jsonschema.Resolved{}
	for _, operation := range file.Operations {
		var body jsonschema.Schema
		if err = json.Unmarshal(operation.Body.Schema, &body); err != nil {
			t.Fatal(err)
		}
		body.Defs = map[string]*jsonschema.Schema{}
		for name, text := range file.Schemas {
			var schema jsonschema.Schema
			if err = json.Unmarshal(text, &schema); err != nil {
				t.Fatal(err)
			}
			if schema.Properties != nil {
				// This is how the package writes the schema false.
				schema.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
			}
			body.Defs[name] = &schema
		}
		if schemas[operation.Path], err = body.Resolve(nil); err != nil {
			t.Fatal(err)
		}
	}
	return schemas
}

func validate(t *testing.T, schema *jsonschema.Resolved, body string) error {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		t.Fatal(err)
	}
	return schema.Validate(value)
}

func TestPDPQuestionsFitTheSpecification(t *testing.T) {
	schemas := bodySchemas(t)
	for name, method := range pdpMethods() {
		t.Run(name, func(t *testing.T) {
			decider, received := servePDP(t, answeringWith(http.StatusOK, method.answer))
			if _, err := method.ask(t.Context(), decider); err != nil {
				t.Fatal(err)
			}
			sent := <-received
			schema := schemas[sent.target]
			if schema == nil {
				t.Fatalf("the specification has no %s", sent.target)
			}
			if err := validate(t, schema, sent.body); err != nil {
				t.Errorf("%s does not fit: %v", sent.body, err)
			}
			// Each name of a field is misspelt in turn, to see that the check finds it.
			for _, field := range []string{
				"user", "action", "resource", "type", "key", "tenant", "tenants",
			} {
				misspelt := strings.ReplaceAll(sent.body, `"`+field+`":`, `"`+field+`x":`)
				if misspelt != sent.body && validate(t, schema, misspelt) == nil {
					t.Errorf("the check accepts %s", misspelt)
				}
			}
		})
	}
}

// TestPDPAnswersThatAreNotClear has answers of the status 200 that are not exactly what the PDP
// answers. None of them is a decision.
func TestPDPAnswersThatAreNotClear(t *testing.T) {
	for name, method := range pdpMethods() {
		answers := method.unclear
		answers["nothing"] = ""
		answers["null"] = "null"
		answers["true"] = "true"
		answers["an empty list"] = "[]"
		answers["not JSON"] = "<html>" + answerMarker
		answers["cut off"] = method.answer[:len(method.answer)/2]
		answers["cut off at the end"] = strings.TrimSuffix(method.answer, "}")
		answers["one more answer"] = method.answer + method.answer
		answers["more text"] = method.answer + answerMarker
		for what, answer := range answers {
			t.Run(name+"/"+what, func(t *testing.T) {
				decider, _ := servePDP(t, answeringWith(http.StatusOK, answer))
				got, err := method.ask(t.Context(), decider)
				if failed := checkUndecided(t, got, err); failed.Status != 0 {
					t.Errorf("the status is %d although the answer cannot be read", failed.Status)
				}
			})
		}
	}
}

// TestPDPStatus has answers that are right in everything but their status.
func TestPDPStatus(t *testing.T) {
	for name, method := range pdpMethods() {
		for _, status := range []int{
			201, 202, 203, 204, 206, 304, 400, 401, 403, 404, 422, 429, 500, 503,
		} {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				decider, _ := servePDP(t, func(w http.ResponseWriter, r *http.Request) {
					if status == http.StatusTooManyRequests {
						w.Header().Set("Retry-After", "7")
					}
					answeringWith(status, method.answer)(w, r)
				})
				got, err := method.ask(t.Context(), decider)
				failed := checkUndecided(t, got, err)
				if failed.Status != status || !strings.Contains(err.Error(), strconv.Itoa(status)) {
					t.Errorf(
						"the status is %d and the error %v, want %d",
						failed.Status,
						err,
						status,
					)
				}
				var wait time.Duration
				if status == http.StatusTooManyRequests {
					wait = 7 * time.Second
				}
				if failed.RetryAfter != wait {
					t.Errorf("the time to wait is %s, want %s", failed.RetryAfter, wait)
				}
			})
		}
	}
}

// TestPDPRedirects has a PDP that sends the question elsewhere, where an answer is waiting.
// net/http would follow most of these without the question.
func TestPDPRedirects(t *testing.T) {
	for name, method := range pdpMethods() {
		other := httptest.NewServer(answeringWith(http.StatusOK, method.answer))
		t.Cleanup(other.Close)
		for where, target := range map[string]string{
			"another host": other.URL, "its own": "/arrived",
		} {
			for _, status := range []int{301, 302, 303, 307, 308} {
				t.Run(fmt.Sprintf("%s/%s/%d", name, where, status), func(t *testing.T) {
					decider, received := servePDP(t, func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path == "/arrived" {
							_, _ = io.WriteString(w, method.answer)
							return
						}
						http.Redirect(w, r, target, status)
					})
					got, err := method.ask(t.Context(), decider)
					if failed := checkUndecided(t, got, err); failed.Status != status {
						t.Errorf("the status is %d, want %d", failed.Status, status)
					}
					if len(received) != 1 {
						t.Errorf("the PDP received %d requests, want 1", len(received))
					}
				})
			}
		}
	}
}

// TestPDPIsBounded has servers that do not answer, answer too much or stop within the answer. It
// runs on the clock of synctest, which stands still but for the wait until the deadline.
func TestPDPIsBounded(t *testing.T) {
	for name, method := range pdpMethods() {
		for what, tt := range map[string]struct {
			handler http.HandlerFunc
			want    error
			took    time.Duration
		}{
			// Without a deadline in the client this never ends, for which synctest fails the test.
			"slow": {func(_ http.ResponseWriter, r *http.Request) {
				// Only once it has read the question does the server see that nobody waits.
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
			}, context.DeadlineExceeded, callTimeout},
			// It is right in everything but its length.
			"long": {
				answeringWith(http.StatusOK, method.answer+strings.Repeat(" ", maxAnswerBytes)),
				httpcall.ErrTooLong, 0,
			},
			// What arrives is a whole answer, but the server announced more.
			"broken off": {func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(method.answer)+1))
				_, _ = io.WriteString(w, method.answer)
			}, nil, 0},
			"gone": {nil, nil, 0},
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					server := httptest.NewTestServer(t, tt.handler)
					if what == "gone" {
						// A connection in memory would wait. The loopback interface refuses it.
						server.Start()
						server.Close()
					}
					decider := newDecider(t, server)
					begun := time.Now()
					got, err := method.ask(t.Context(), decider)
					took := time.Since(begun)
					failed := checkUndecided(t, got, err)
					if failed.Status != 0 || (tt.want != nil && !errors.Is(err, tt.want)) {
						t.Errorf("the status is %d and the error %v, want %v",
							failed.Status, err, tt.want)
					}
					if took != tt.took {
						t.Errorf("it took %s, want %s", took, tt.took)
					}
				})
			})
		}
	}
}

// TestPDPRefusesTextThatIsNotUTF8 has names that JSON cannot hold. A replacement for the bad bytes
// would make them another name, and the answer one about somebody or something else.
func TestPDPRefusesTextThatIsNotUTF8(t *testing.T) {
	const bad = "ASKED\xff"
	for name, ask := range map[string]func(*Decider) (any, error){
		"Check": func(d *Decider) (any, error) {
			return d.Check(t.Context(), Question{User: bad, Action: "read", Resource: document})
		},
		"CheckBulk": func(d *Decider) (any, error) {
			return d.CheckBulk(t.Context(), []Question{
				{User: "dana", Action: "read", Resource: document},
				{User: "dana", Action: bad, Resource: document},
			})
		},
		"WhoCan": func(d *Decider) (any, error) {
			return d.WhoCan(t.Context(), "read", Resource{Type: "doc", Key: bad, Tenant: "acme"})
		},
		"WhatCan": func(d *Decider) (any, error) {
			return d.WhatCan(t.Context(), "dana", []string{bad})
		},
	} {
		t.Run(name, func(t *testing.T) {
			decider, received := servePDP(
				t,
				answeringWith(http.StatusOK, pdpMethods()[name].answer),
			)
			got, err := ask(decider)
			checkUndecided(t, got, err)
			if len(received) > 0 {
				t.Errorf("the PDP received %+v", <-received)
			}
		})
	}
}

func TestNewPDPRefuses(t *testing.T) {
	const good = "https://pdp.permit.test"
	for name, tt := range map[string]struct {
		baseURL    string
		httpClient *http.Client
	}{
		"no URL":         {"", &http.Client{}},
		"another scheme": {"ftp://pdp.permit.test", &http.Client{}},
		"a user":         {"https://user:permit_key_FAKE@pdp.permit.test", &http.Client{}},
		"a query":        {good + "?key=permit_key_FAKE", &http.Client{}},
		"no HTTP client": {good, nil},
	} {
		t.Run(name, func(t *testing.T) {
			pdp, err := NewPDP(tt.baseURL, tt.httpClient)
			if pdp != nil || err == nil {
				t.Fatalf("got %v, %v", pdp, err)
			}
			checkText(t, err)
		})
	}
}

// TestPDPSpans checks that a question has a span in the trace of its call, which says how it went
// and nothing of what it was about.
func TestPDPSpans(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	ctx, call := provider.Tracer("").Start(t.Context(), "call")
	defer call.End()
	decider, _ := servePDP(t, answeringWith(http.StatusForbidden, answerMarker))
	_, err := decider.Check(ctx, Question{User: "dana-ASKED", Action: "read", Resource: document})
	checkUndecided(t, false, err)
	ended := spans.GetSpans()
	if len(ended) != 1 || ended[0].Name != "PDP POST" || ended[0].Status.Code != codes.Error ||
		ended[0].SpanContext.TraceID() != call.SpanContext().TraceID() {
		t.Fatalf("the spans are %+v", ended)
	}
	names := make([]string, len(ended[0].Attributes))
	for i, attribute := range ended[0].Attributes {
		names[i] = string(attribute.Key)
	}
	want := []string{"http.request.method", "http.response.status_code"}
	if !slices.Equal(names, want) {
		t.Errorf("the span has %q, want %q", names, want)
	}
}
