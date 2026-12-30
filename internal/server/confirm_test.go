package server_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/plan"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/standin"
	"github.com/permitio/permit-mcp/v2/internal/tools"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
)

const (
	confirmOrg = "aaaaaaaa-0000-4000-8000-00000000000a"
	rolePath   = "/v2/schema/shop/prod/roles/editor"
	// The project and the environment have the id of the organization too, by which an apply finds
	// the role.
	rolePathByID        = "/v2/schema/" + confirmOrg + "/" + confirmOrg + "/roles/editor"
	environmentPath     = "/v2/projects/shop/envs/prod"
	environmentPathByID = "/v2/projects/" + confirmOrg + "/envs/" + confirmOrg
	environment         = `{"id": "` + confirmOrg + `", "project_id": "` + confirmOrg + `",
		"organization_id": "` + confirmOrg + `", "key": "prod", "name": "Production"}`
)

// oneRole has the Permit API know one role, which writes give a permission and delete, in an
// environment, which a write renames. It returns the methods of the writes so far.
func oneRole(services *standin.Services) func() []string {
	var mu sync.Mutex
	var writes []string
	role := `{"id": "` + confirmOrg + `", "key": "editor", "name": "Editor", "permissions": []}`
	around := environment
	byKey := strings.NewReplacer(rolePathByID, rolePath, environmentPathByID, environmentPath)
	services.Otherwise(func(
		_ standin.Service, method, path string, _ url.Values, _ string,
	) (standin.Answer, bool) {
		mu.Lock()
		defer mu.Unlock()
		if method != http.MethodGet {
			writes = append(writes, method)
		}
		path = byKey.Replace(path)
		switch {
		case path == environmentPath:
			if method == http.MethodPatch {
				around = strings.Replace(around, "Production", "Live", 1)
			}
			return standin.Answer{Body: around}, method != http.MethodDelete
		case method == http.MethodPost && path == rolePath+"/permissions":
			role = strings.Replace(role, "[]", `["doc:read"]`, 1)
		case strings.HasSuffix(path, "/condition_sets/__autogen_editor"):
			return standin.Answer{Status: http.StatusNotFound, Body: `{}`}, method == http.MethodGet
		case path != rolePath: // What hangs on the role.
			return standin.Answer{Body: `{"data": [], "total_count": 0, "page_count": 0}`},
				method == http.MethodGet
		case method == http.MethodDelete:
			role = ""
			return standin.Answer{Status: http.StatusNoContent}, true
		case role == "":
			return standin.Answer{Status: http.StatusNotFound, Body: `{}`}, true
		}
		return standin.Answer{Body: role}, true
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(writes)
	}
}

// changing returns what a server needs to change things in the stand-ins, over HTTP for the caller
// and over stdio with an API key.
func changing(t *testing.T, services *standin.Services, log *audit.Log, http bool) tools.Deps {
	t.Helper()
	operations, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := plan.NewSigner(logging.NewSecret("permit_key_FAKE_of_at_least_32_characters"))
	if err != nil {
		t.Fatal(err)
	}
	deps := tools.Deps{
		Catalog: operations, Audit: log, APIKey: !http,
		Changes: &tools.Changes{Plans: signer, Claims: valkey.NewMemory()},
	}
	if http {
		deps.API, deps.PDP, err = services.ExchangeClients()
	} else {
		deps.API, deps.PDP, err = services.APIKeyClients(
			services.GiveServerKey(confirmOrg, "", ""))
	}
	if err != nil {
		t.Fatal(err)
	}
	return deps
}

// serveHTTPFor serves s over HTTP to caller. The function that it returns ends the server once all
// calls have their records.
func serveHTTPFor(
	t *testing.T, s *server.Server, log *audit.Log, caller *oauth.Caller,
) (mcp.Transport, func()) {
	t.Helper()
	verify := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{
			Expiration: caller.ExpiresAt, Extra: map[string]any{"permit.caller": caller},
		}, nil
	}
	h, err := server.NewHTTPServer(s, config(server.HTTPConfig{Audit: log}), server.Auth{
		Protect: auth.RequireBearerToken(verify, nil), Challenge: challenge,
	})
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewTestServer(t, h.Handler())
	client := listening.Client() // It starts the server, which has no URL before.
	return &mcp.StreamableClientTransport{
		Endpoint:             listening.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: signedIn{client.Transport}},
		DisableStandaloneSSE: true,
	}, listening.Close
}

// serveStdioFor is serveHTTPFor over stdio. The client ends the server by closing the connection.
func serveStdioFor(t *testing.T, s *server.Server, log *audit.Log) (mcp.Transport, func()) {
	t.Helper()
	stdin, toServer := io.Pipe()
	fromServer, stdout := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- server.ServeStdio(t.Context(), s, log, stdin, stdout)
		_ = stdout.Close()
	}()
	return &mcp.IOTransport{Reader: fromServer, Writer: toServer}, func() {
		if err := <-done; err != nil && !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("ServeStdio returned %v", err)
		}
	}
}

// stopping has the server stop at the moment when nothing holds a change back any more.
type stopping struct {
	tools.Claims
	stop func()
}

// Claim implements tools.Claims. It returns once the call has learned of the stop.
func (s stopping) Claim(ctx context.Context, id uuid.UUID, until time.Time) (bool, error) {
	first, err := s.Claims.Claim(ctx, id, until)
	s.stop()
	<-ctx.Done()
	return first, err
}

// TestAStopDuringAChange stops a server over stdio while a person reads its question, and right
// before it sends the change. The first one ends as canceled, as nobody dismissed the question. The
// second one goes on, and ServeStdio, with which the process ends, waits for its record.
func TestAStopDuringAChange(t *testing.T) {
	for name, tt := range map[string]struct {
		version          string
		whileAsked       bool
		writes, outcomes []string
	}{
		"the question":         {legacy, true, nil, []string{"ok", "canceled"}},
		"the write, " + legacy: {legacy, false, []string{"POST"}, []string{"ok", "ok"}},
		"the write, " + latest: {latest, false, []string{"POST"}, []string{"ok", "asked", "ok"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				services := standin.Start()
				t.Cleanup(services.Close)
				writes := oneRole(services)
				logs := new(lockedBuffer)
				logger := slog.New(slog.NewJSONHandler(logs, nil))
				log := audit.New(logger, nil)
				ctx, stop := context.WithCancel(t.Context())
				deps := changing(t, services, log, false)
				if !tt.whileAsked {
					deps.Changes.Claims = stopping{deps.Changes.Claims, stop}
				}
				s := server.New("v9.9.9", deps, logger)
				stdin, toServer := io.Pipe()
				fromServer, stdout := io.Pipe()
				done := make(chan error, 1)
				go func() {
					done <- server.ServeStdio(ctx, s, log, stdin, stdout)
					// The client gets no answer after the stop, and waits until this.
					_ = stdout.Close()
				}()
				client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"},
					&mcp.ClientOptions{ElicitationHandler: func(
						ctx context.Context, _ *mcp.ElicitRequest,
					) (*mcp.ElicitResult, error) {
						if tt.whileAsked {
							stop()
							<-ctx.Done()
							return nil, ctx.Err()
						}
						return &mcp.ElicitResult{
							Action: "accept", Content: map[string]any{"confirm": true},
						}, nil
					}})
				session, err := client.Connect(t.Context(),
					&mcp.IOTransport{Reader: fromServer, Writer: toServer},
					&mcp.ClientSessionOptions{ProtocolVersion: tt.version})
				if err != nil {
					t.Fatal(err)
				}
				input, _ := planForRole(t, session, nil, "assign_permissions_to_role",
					map[string]any{"permissions": []string{"doc:read"}})
				_, _ = session.CallTool(t.Context(),
					&mcp.CallToolParams{Name: "apply_policy_change", Arguments: input})
				stop() // An apply that fails too early has not stopped the server.
				if err = <-done; err == nil ||
					!strings.Contains(err.Error(), "not finished in time") {
					t.Errorf("ServeStdio returned %v", err)
				}
				if got := writes(); !slices.Equal(got, tt.writes) {
					t.Errorf("the Permit API got the writes %q, want %q", got, tt.writes)
				}
				if got := outcomes(t, logs, ""); !slices.Equal(got, tt.outcomes) {
					t.Errorf("the records are %q, want %q", got, tt.outcomes)
				}
				if err = services.Err(); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

// changeRole plans an operation on the role, or on its environment, and applies the plan. It
// returns what plan_change says about the person, and the text of what the apply ends with, or none
// when it made the change. Both calls have meta.
func changeRole(
	t *testing.T, session *mcp.ClientSession, meta mcp.Meta, operation, tool string,
	body map[string]any,
) (string, string) {
	t.Helper()
	input, confirmation := planForRole(t, session, meta, operation, body)
	applied, err := session.CallTool(t.Context(),
		&mcp.CallToolParams{Meta: meta, Name: tool, Arguments: input})
	if err != nil {
		t.Fatal(err)
	}
	if applied.IsError {
		return confirmation, textOf(t, applied)
	}
	return confirmation, ""
}

// planForRole plans an operation on the role, or on its environment. It returns what applies the
// plan, and what plan_change says about the person.
func planForRole(
	t *testing.T, session *mcp.ClientSession, meta mcp.Meta, operation string,
	body map[string]any,
) (map[string]any, string) {
	t.Helper()
	arguments := map[string]any{"proj_id": "shop", "env_id": "prod"}
	if operation != "update_environment" {
		arguments["role_id"] = "editor"
	}
	if body != nil {
		arguments["body"] = body
	}
	input := map[string]any{
		"operation": operation, "organization_id": confirmOrg, "arguments": arguments,
	}
	planned, err := session.CallTool(t.Context(),
		&mcp.CallToolParams{Meta: meta, Name: "plan_change", Arguments: input})
	if err != nil {
		t.Fatal(err)
	}
	if planned.IsError {
		t.Fatalf("plan_change answers %s", textOf(t, planned))
	}
	found, _ := planned.StructuredContent.(map[string]any)
	confirmation, _ := found["confirmation"].(string)
	// The server makes some changes for no client that cannot ask, whatever the plan id is.
	input["plan_id"] = cmp.Or(found["plan_id"], any("none"))
	return input, confirmation
}

func textOf(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	text, err := json.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// TestChangesAreConfirmed has a client of the SDK give a role a permission, delete the role and
// rename the environment, over HTTP and stdio and in both versions of the protocol. The person sees
// each question before anything is written. Over HTTP the server cannot ask in the older version,
// so it only gives the permission. In that version, what a call says of its client does not count.
func TestChangesAreConfirmed(t *testing.T) {
	const (
		willAsk = "The apply tool asks the person"
		cannot  = "cannot show them a question of the server"
	)
	says := func(capabilities map[string]any) mcp.Meta {
		return mcp.Meta{"io.modelcontextprotocol/clientCapabilities": capabilities}
	}
	for name, tt := range map[string]struct {
		http              bool
		version           string
		meta              mcp.Meta
		questions, writes []string
		confirmation      string
		refusal           string
		outcomes          []string
	}{
		"http " + latest: {
			true, latest, nil,
			[]string{"doc:read", "Delete", "Live"},
			[]string{"POST", "DELETE", "PATCH"},
			willAsk, "",
			[]string{"ok", "asked", "ok", "ok", "asked", "ok", "ok", "asked", "ok"},
		},
		"http " + legacy: {
			true, legacy, says(map[string]any{"elicitation": map[string]any{}}), nil,
			[]string{"POST"},
			cannot, "Use a client that supports elicitation",
			[]string{"ok", "ok", "ok", "refused", "ok", "refused"},
		},
		"stdio " + latest: {
			false, latest, nil,
			[]string{"doc:read", "Delete", "Live"},
			[]string{"POST", "DELETE", "PATCH"},
			willAsk, "",
			[]string{"ok", "asked", "ok", "ok", "asked", "ok", "ok", "asked", "ok"},
		},
		"stdio " + legacy: {
			false, legacy, says(map[string]any{}),
			[]string{"doc:read", "Delete", "Live"},
			[]string{"POST", "DELETE", "PATCH"},
			willAsk, "",
			[]string{"ok", "ok", "ok", "ok", "ok", "ok"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				services := standin.Start()
				t.Cleanup(services.Close)
				writes := oneRole(services)
				logs := new(lockedBuffer)
				logger := slog.New(slog.NewJSONHandler(logs, nil))
				log := audit.New(logger, nil)
				s := server.New("v9.9.9", changing(t, services, log, tt.http), logger)
				var transport mcp.Transport
				var end func()
				member := ""
				if tt.http {
					caller := services.SignIn(confirmOrg, oauth.ScopeRead, oauth.ScopePolicyWrite,
						oauth.ScopeDelete, oauth.ScopeAdmin)
					member = caller.Subject
					transport, end = serveHTTPFor(t, s, log, caller)
				} else {
					transport, end = serveStdioFor(t, s, log)
				}

				var questions []string
				client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"},
					&mcp.ClientOptions{ElicitationHandler: func(
						_ context.Context, req *mcp.ElicitRequest,
					) (*mcp.ElicitResult, error) {
						if got := writes(); len(got) != len(questions) {
							t.Errorf("question %d comes after the writes %q", len(questions)+1, got)
						}
						questions = append(questions, req.Params.Message)
						return &mcp.ElicitResult{
							Action: "accept", Content: map[string]any{"confirm": true},
						}, nil
					}})
				session, err := client.Connect(t.Context(), transport,
					&mcp.ClientSessionOptions{ProtocolVersion: tt.version})
				if err != nil {
					t.Fatal(err)
				}
				said, refusal := changeRole(t, session, tt.meta, "assign_permissions_to_role",
					"apply_policy_change", map[string]any{"permissions": []string{"doc:read"}})
				if !strings.Contains(said, tt.confirmation) || refusal != "" {
					t.Errorf("the plan to give a permission says %q, and the apply ends with %q",
						said, refusal)
				}
				for _, change := range []struct {
					operation, tool string
					body            map[string]any
				}{
					{"delete_role", "apply_delete", nil},
					{"update_environment", "apply_admin_change", map[string]any{"name": "Live"}},
				} {
					said, refusal = changeRole(
						t, session, tt.meta, change.operation, change.tool, change.body)
					if !strings.Contains(said, tt.confirmation) ||
						(refusal != "") != (tt.refusal != "") ||
						!strings.Contains(refusal, tt.refusal) {
						t.Errorf("the plan of %s says %q, and the apply ends with %q",
							change.operation, said, refusal)
					}
				}
				if err = session.Close(); err != nil {
					t.Error(err)
				}
				end()

				if got := writes(); !slices.Equal(got, tt.writes) {
					t.Errorf("the Permit API got the writes %q, want %q", got, tt.writes)
				}
				if !slices.EqualFunc(questions, tt.questions, strings.Contains) {
					t.Errorf("the person got the questions %q, want %q", questions, tt.questions)
				}
				if got := outcomes(t, logs, member); !slices.Equal(got, tt.outcomes) {
					t.Errorf("the records are %q, want %q", got, tt.outcomes)
				}
				if err = services.Err(); err != nil {
					t.Error(err)
				}
			})
		})
	}
}
