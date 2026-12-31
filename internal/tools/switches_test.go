package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	files "github.com/permitio/permit-mcp/v2/internal/switches"
)

// turned is a state of the switches.
type turned struct {
	changes       bool
	organizations []string
}

// allOn is the state in which these tests make their plans: only the organization A is listed.
var allOn = turned{true, []string{orgA}}

// switches stands in for the file with the switches.
type switches struct {
	mu      sync.Mutex
	now     turned
	blocked string // the login or the id at Permit of the member who is blocked
	// next, when there is one, takes the place of the two after this many more answers.
	next    *edit
	answers int
}

// edit is what a file says that takes the place of another.
type edit struct {
	to      turned
	blocked string
}

// answer returns the state that an answer is of.
func (s *switches) answer() edit {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := edit{s.now, s.blocked}
	if s.next == nil {
		return now
	}
	if s.answers--; s.answers == 0 {
		s.now, s.blocked, s.next = s.next.to, s.next.blocked, nil
	}
	return now
}

// replace has the state before, and after this many answers the other one.
func (s *switches) replace(before, after edit, answers int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now, s.blocked, s.next, s.answers = before.to, before.blocked, &after, answers
}

func (e edit) serves(organization uuid.UUID) bool {
	return slices.Contains(e.to.organizations, organization.String())
}

func (e edit) blocks(login string, id uuid.UUID) bool {
	return e.blocked != "" && (login == e.blocked || id.String() == e.blocked)
}

// Changes implements Switches.
func (s *switches) Changes() bool { return s.answer().to.changes }

// Serves implements Switches.
func (s *switches) Serves(organization uuid.UUID) bool { return s.answer().serves(organization) }

// Blocks implements Switches.
func (s *switches) Blocks(login string, id uuid.UUID) bool { return s.answer().blocks(login, id) }

// MayChange implements Switches.
func (s *switches) MayChange(organization uuid.UUID, login string, id uuid.UUID) bool {
	now := s.answer()
	return now.to.changes && now.serves(organization) && !now.blocks(login, id)
}

// block blocks this login or person and nobody else. An empty text blocks nobody.
func (s *switches) block(member string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocked = member
}

func (s *switches) turn(to turned) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = to
}

// charges counts from now on the calls that are charged to an organization.
func (b *bench) charges() (charged func() int64) {
	counter := &sharedCounts{counted: map[string]int64{}}
	b.registry.organization = limits.NewShared(
		"organization", organizationLimit, counter, b.registry.deps.Logger)
	return func() int64 {
		counter.mu.Lock()
		defer counter.mu.Unlock()
		var all int64
		for _, count := range counter.counted {
			all += count
		}
		return all
	}
}

// switched is a server with switches and every tool that acts in an organization.
type switched struct {
	*bench
	*switches

	permit  *permit
	made    *claims
	charged func() int64
	// asked is how many questions the PDP got, and questions are those that the person got.
	asked     atomic.Int64
	questions *[]*mcp.ElicitParams
}

func newSwitched(t *testing.T) *switched {
	t.Helper()
	p := &permit{now: roleAnswers(aRole)}
	p.change("/v2/api-key/shop/prod",
		`{"organization_id": "`+orgA+`", "secret": "permit_key_FAKE_prod"}`)
	b, made := applyBench(t, p)
	s := &switched{
		bench: b, switches: &switches{now: allOn}, permit: p, made: made,
		charged: b.charges(), questions: b.asked(agrees),
	}
	pdp, err := permitapi.NewPDP("http://pdp.permit.test", httptest.NewTestServer(t,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.asked.Add(1)
			body, _ := io.ReadAll(r.Body)
			_, _, answer := allowAll(sent{path: r.URL.Path, body: string(body)})
			_, _ = io.WriteString(w, answer)
		})).Client())
	if err != nil {
		t.Fatal(err)
	}
	b.registry.deps.PDP, b.registry.deps.Switches = pdp, s.switches
	add(b.registry, read())
	add(b.registry, checkTool())
	add(b.registry, checkBulkTool())
	add(b.registry, whoCanTool())
	add(b.registry, whatCanTool())
	return s
}

// addWhoami adds the one tool that also answers a member whose organization is not served.
func (s *switched) addWhoami() {
	s.permit.change("/v2/orgs", `[{"id": "`+orgA+`", "key": "a", "name": "A"}]`)
	s.permit.change("/v2/projects", `[]`)
	add(s.registry, whoami())
}

// beforeConfirm has the next apply run do in its last request to Permit before the claim.
func (s *switched) beforeConfirm(do func()) {
	// The first of these requests opens the session, and the second is the one of Confirm.
	confirms := 0
	s.through(subjects{}, hooked{inProcess{s.permit}, func(r *http.Request) *http.Response {
		if r.URL.Path == "/v2/orgs/active/org" {
			if confirms++; confirms == 2 {
				do()
			}
		}
		return nil
	}})
}

// tierWrites are an operation of each tier with its arguments, by the tool that applies it.
var tierWrites = map[string]struct{ operation, arguments string }{
	"apply_data_change": {"create_tenant", newTenant},
	"apply_policy_change": {
		"assign_permissions_to_role",
		`{"role_id": "editor", "body": {"permissions": ["doc:share"]}}`,
	},
	"apply_delete":       {"delete_role", `{"role_id": "editor"}`},
	"apply_admin_change": {"update_environment", `{"body": {"name": "Live"}}`},
}

// input returns what a call of the tool in the organization A takes. For an apply tool it makes the
// plan.
func (s *switched) input(tool string) map[string]any {
	s.t.Helper()
	if write, applies := tierWrites[tool]; applies {
		return applyIn(s.plan(write.operation, write.arguments), write.arguments)
	}
	switch tool {
	case toolRead:
		return planIn("get_role", `{"role_id": "editor"}`)
	case toolPlan:
		return planIn("update_role", rename)
	}
	decision := decisionTools()[tool]
	decision["organization_id"] = orgA
	return decision
}

// refusedBy returns what a tool answers when it refuses with text. One that decides says first that
// this is not its decision.
func refusedBy(tool, text string) string {
	if _, decides := decisionTools()[tool]; decides {
		return "There is no decision, and this is not a denial. " + text
	}
	return text
}

// TestSwitchedOff turns the switches off before a call of each tool that acts in an organization,
// for an apply between it and its plan, and on again after it.
func TestSwitchedOff(t *testing.T) {
	t.Parallel()
	reads := append(slices.Collect(maps.Keys(decisionTools())), toolRead)
	changes := append(slices.Collect(maps.Keys(tierWrites)), toolPlan)
	for name, tt := range map[string]struct {
		to    turned
		tools []string
		want  string
	}{
		"changes": {turned{false, []string{orgA}}, changes, textChangesOff},
		"the organization": {
			turned{true, []string{orgB}}, slices.Concat(reads, changes), textNotServed,
		},
		// It is not told of changes when it cannot use the server at all.
		"both": {turned{}, changes, textNotServed},
	} {
		for _, tool := range tt.tools {
			t.Run(name+" "+tool, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := newSwitched(t)
					in := s.input(tool)
					s.turn(tt.to)
					charged := s.charged()
					wantRefusal(t, s.bench, s.permit, s.made, tool, in,
						refusal{refusedBy(tool, tt.want), audit.Refused}, false)
					record := s.lastRecord()
					if record["organization"] != orgA || record["member_id"] != memberID {
						t.Errorf("the record is %v", record)
					}
					if s.asked.Load() > 0 || len(*s.questions) > 0 {
						t.Errorf("the PDP got %d questions and the person %d",
							s.asked.Load(), len(*s.questions))
					}
					if got := s.charged(); tt.want == textNotServed && got != charged {
						t.Errorf("%d calls were charged to the organization", got-charged)
					}

					s.turn(allOn)
					if text, failed := s.call(tool, in); failed {
						t.Errorf("once all is on again it answers %q", text)
					}
					if _, applies := tierWrites[tool]; !applies {
						return
					}
					text, failed := s.call(tool, in)
					if _, written := s.permit.sent(); !failed || len(written) != 1 ||
						s.made.count() != 1 {
						t.Errorf("a second apply answers %q; it wrote %q and claimed %d plans",
							text, written, s.made.count())
					}
				})
			})
		}
	}
}

// TestNoScopeIsNeededWhileChangesAreOff has a caller who may only read. Nobody is asked to grant a
// scope that no call can use, and nobody gets around one when changes are turned on.
func TestNoScopeIsNeededWhileChangesAreOff(t *testing.T) {
	t.Parallel()
	for _, tool := range append(slices.Collect(maps.Keys(tierWrites)), toolPlan) {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				in := s.input(tool)
				arguments, err := json.Marshal(in)
				if err != nil {
					t.Fatal(err)
				}
				s.caller = member("dana", oauth.ScopeRead)
				// The client can show a person the question that some changes need.
				forms := mcp.Meta{
					mcp.MetaKeyProtocolVersion:    newProtocol,
					mcp.MetaKeyClientCapabilities: map[string]any{"elicitation": map[string]any{}},
				}
				usual, targets := s.registry.byName[tool].Needs(arguments, forms)
				if usual == oauth.ScopeRead || len(targets) == 0 {
					t.Fatalf("it needs %q for %v", usual, targets)
				}
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{usual, audit.MissingScope}, false)

				s.turn(turned{false, []string{orgA}})
				got, same := s.registry.byName[tool].Needs(arguments, forms)
				if got != oauth.ScopeRead || !slices.Equal(same, targets) {
					t.Errorf("while changes are off it needs %q for %v", got, same)
				}
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{textChangesOff, audit.Refused}, false)
			})
		})
	}
	// The scope to read is needed all the same.
	synctest.Test(t, func(t *testing.T) {
		s := newSwitched(t)
		s.turn(turned{false, []string{orgA}})
		s.caller = member("dana", oauth.ScopeAdmin)
		wantRefusal(t, s.bench, s.permit, s.made, toolRead, s.input(toolRead),
			refusal{oauth.ScopeRead, audit.MissingScope}, false)
	})
}

// TestReadingGoesOnWithoutChanges has every tool that only reads.
func TestReadingGoesOnWithoutChanges(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newSwitched(t)
		s.turn(turned{false, []string{orgA}})
		for _, tool := range append(slices.Collect(maps.Keys(decisionTools())), toolRead) {
			if text, failed := s.call(tool, s.input(tool)); failed {
				t.Errorf("%s answers %q", tool, text)
			}
		}
	})
}

// TestAMemberOfTwoOrganizationsWithOneListed checks that the list does not choose for them: a call
// without an organization_id would move from one to the other when somebody changes it.
func TestAMemberOfTwoOrganizationsWithOneListed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		_, choose := explain(new(permitapi.ChooseOrganizationError), false)
		s := newSwitched(t)
		for _, listed := range []string{orgA, orgB} {
			s.turn(turned{true, []string{listed}})
			for _, tool := range []string{toolRead, toolPlan} {
				for _, asked := range []string{orgA, orgB} {
					in := s.input(tool)
					in["organization_id"] = asked
					if asked != listed {
						wantRefusal(t, s.bench, s.permit, s.made, tool, in,
							refusal{textNotServed, audit.Refused}, false)
					} else if text, failed := s.call(tool, in); failed ||
						!strings.Contains(text, asked) {
						t.Errorf("%s in the listed one answers %q", tool, text)
					}
				}
				in := s.input(tool)
				delete(in, "organization_id")
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{choose, audit.InvalidInput}, false)
			}
		}
	})
}

// TestSwitchedOffDuringAnApply turns the switches off in the last request to Permit before the
// claim. The plan is not used up, and works once all is on again.
func TestSwitchedOffDuringAnApply(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		to   turned
		want string
	}{
		"changes":          {turned{false, []string{orgA}}, textChangesOff},
		"the organization": {turned{true, []string{orgB}}, textNotServed},
		"both":             {turned{}, textNotServed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				in := s.input("apply_data_change")
				s.beforeConfirm(func() { s.turn(tt.to) })
				wantRefusal(t, s.bench, s.permit, s.made, "apply_data_change", in,
					refusal{tt.want, audit.Refused}, true)
				s.turn(allOn)
				text, failed := s.call("apply_data_change", in)
				if _, written := s.permit.sent(); failed || len(written) != 1 ||
					s.made.count() != 1 {
					t.Errorf("once all is on again it answers %q; it wrote %q and claimed %d plans",
						text, written, s.made.count())
				}
			})
		})
	}
}

// blockedText is what a member reads who is blocked, whatever they call.
const blockedText = "This server is not open to you, and this call did nothing. Do not call it" +
	" again. Tell the person to write to Permit's support at support@permit.io."

// TestABlockedMember blocks a member before a call of each tool, for an apply between it and its
// plan, and then lets them in again. Their colleague goes on meanwhile.
func TestABlockedMember(t *testing.T) {
	t.Parallel()
	for _, tool := range slices.Concat(slices.Collect(maps.Keys(decisionTools())),
		slices.Collect(maps.Keys(tierWrites)), []string{toolRead, toolPlan, "whoami"}) {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				s.addWhoami()
				in := map[string]any{"organization_id": orgA}
				if tool != "whoami" {
					in = s.input(tool)
				}
				dana, charged := s.caller, s.charged()
				s.block("dana")
				// They are told so before anything else that would refuse them.
				for _, to := range []turned{allOn, {}} {
					s.turn(to)
					for _, scopes := range [][]string{allScopes, {oauth.ScopeRead}, {}} {
						s.caller = member("dana", scopes...)
						wantRefusal(t, s.bench, s.permit, s.made, tool, in,
							refusal{refusedBy(tool, blockedText), audit.Refused}, false)
					}
				}
				// Permit is not asked who they are.
				record := s.lastRecord()
				if record["member"] != "dana" || record["member_id"] != "" ||
					record["organization"] != "" {
					t.Errorf("the record is %v", record)
				}
				if s.asked.Load() > 0 || len(*s.questions) > 0 || s.charged() != charged {
					t.Errorf("the PDP got %d questions, the person %d, and %d calls were charged",
						s.asked.Load(), len(*s.questions), s.charged()-charged)
				}

				s.turn(allOn)
				s.caller = member("Dana", allScopes...)
				if text, _ := s.call(tool, in); strings.Contains(text, "not open to you") {
					t.Errorf("the colleague reads %q", text)
				}
				s.caller = dana
				s.block("")
				if text, failed := s.call(tool, in); failed {
					t.Errorf("once they are let in again it answers %q", text)
				}
			})
		})
	}
}

// noamID is the id at Permit of Noam, a colleague of Dana.
const noamID = "22222222-0000-4000-8000-000000000002"

// knowNoam has Permit answer Noam with an id of their own. With any other login, Permit knows the
// caller as Dana.
func (s *switched) knowNoam() {
	noam := strings.Replace(meWith(grantOf("org", "admin", orgA, "", ""),
		grantOf("org", "read", orgB, "", "")), memberID, noamID, 1)
	s.through(subjects{}, hooked{inProcess{s.permit}, func(r *http.Request) *http.Response {
		if r.URL.Path == "/v2/members/me" && r.Header.Get("Authorization") == "Bearer noam" {
			return answered(http.StatusOK, "", noam)
		}
		return nil
	}})
}

// TestAPersonIsBlockedWithEveryLogin blocks Dana by their id at Permit, who comes with two logins,
// for an apply between it and its plan. Their colleague goes on meanwhile.
func TestAPersonIsBlockedWithEveryLogin(t *testing.T) {
	t.Parallel()
	logins := []string{"dana", "google-oauth2|105"}
	for _, tool := range slices.Concat(slices.Collect(maps.Keys(decisionTools())),
		slices.Collect(maps.Keys(tierWrites)), []string{toolRead, toolPlan, "whoami"}) {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				s.addWhoami()
				s.knowNoam()
				inputs := map[string]map[string]any{}
				for _, login := range append(slices.Clone(logins), "noam") {
					s.caller = member(login, allScopes...)
					if inputs[login] = map[string]any{"organization_id": orgA}; tool != "whoami" {
						inputs[login] = s.input(tool)
					}
				}
				charged := s.charged()
				s.block(memberID)
				// They are told so before anything else that would refuse them.
				for _, to := range []turned{allOn, {}} {
					s.turn(to)
					for _, login := range logins {
						s.caller = member(login, allScopes...)
						// They are a member of A and B, and so of several when they name none.
						for _, organization := range []string{
							orgA, "", "cccccccc-0000-4000-8000-00000000000c",
						} {
							in := maps.Clone(inputs[login])
							if in["organization_id"] = organization; organization == "" {
								delete(in, "organization_id")
							}
							wantRefusal(t, s.bench, s.permit, s.made, tool, in,
								refusal{blockedText, audit.Refused}, false)
							record := s.lastRecord()
							if record["member"] != login || record["member_id"] != memberID {
								t.Errorf("the record is %v", record)
							}
						}
					}
				}
				if s.asked.Load() > 0 || len(*s.questions) > 0 || s.charged() != charged {
					t.Errorf("the PDP got %d questions, the person %d, and %d calls were charged",
						s.asked.Load(), len(*s.questions), s.charged()-charged)
				}

				s.turn(allOn)
				s.caller = member("noam", allScopes...)
				if text, failed := s.call(tool, inputs["noam"]); failed ||
					s.lastRecord()["member_id"] != noamID {
					t.Errorf("the colleague reads %q, and the record is %v", text, s.lastRecord())
				}
				s.block("")
				for _, login := range logins {
					s.caller = member(login, allScopes...)
					if text, failed := s.call(tool, inputs[login]); failed {
						t.Errorf("once they are let in again it answers %q", text)
					}
				}
			})
		})
	}
}

// TestBlockedDuringAnApply blocks a member in the last request to Permit before the claim, alone or
// together with all else, which they are not told of. Nothing is written, and the plan is not used
// up.
func TestBlockedDuringAnApply(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"dana", memberID} {
		for name, to := range map[string]turned{"alone": allOn, "with all else": {}} {
			t.Run(entry+" "+name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := newSwitched(t)
					in := s.input("apply_data_change")
					s.beforeConfirm(func() {
						s.block(entry)
						s.turn(to)
					})
					wantRefusal(t, s.bench, s.permit, s.made, "apply_data_change", in,
						refusal{blockedText, audit.Refused}, true)
					s.block("")
					s.turn(allOn)
					text, failed := s.call("apply_data_change", in)
					if _, written := s.permit.sent(); failed || len(written) != 1 ||
						s.made.count() != 1 {
						t.Errorf("once they are let in again it answers %q, wrote %q, claimed %d",
							text, written, s.made.count())
					}
				})
			})
		}
	}
}

// opening are switches with an edit that opens the organization A and blocks Dana, who is in it, by
// this entry. It arrives when a call asks about the organization, so after the call has asked about
// them.
type opening struct {
	*switches

	entry string
}

// Serves implements Switches.
func (o opening) Serves(organization uuid.UUID) bool {
	o.block(o.entry)
	o.turn(allOn)
	return o.switches.Serves(organization)
}

// closing are switches with an edit that closes the organization A and lets the one in who was
// blocked. It arrives right after a call has asked about the organization.
type closing struct{ *switches }

// Serves implements Switches.
func (c closing) Serves(organization uuid.UUID) bool {
	served := c.switches.Serves(organization)
	c.block("")
	c.turn(turned{true, []string{orgB}})
	return served
}

// TestBlockedWhileACallBegins has a call that neither the switches before the edit nor those after
// it allow. A mix of the two would.
func TestBlockedWhileACallBegins(t *testing.T) {
	t.Parallel()
	for _, tool := range append(
		slices.Collect(maps.Keys(decisionTools())), toolRead, toolPlan, "whoami") {
		for _, entry := range []string{"dana", memberID} {
			t.Run(tool+" "+entry, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := newSwitched(t)
					s.addWhoami()
					in := map[string]any{"organization_id": orgA}
					if tool != "whoami" {
						in = s.input(tool)
					}
					charged := s.charged()
					s.turn(turned{true, []string{orgB}})
					s.registry.deps.Switches = opening{s.switches, entry}
					wantRefusal(t, s.bench, s.permit, s.made, tool, in,
						refusal{blockedText, audit.Refused}, false)
					s.turn(allOn)
					s.block(entry)
					s.registry.deps.Switches = closing{s.switches}
					wantRefusal(t, s.bench, s.permit, s.made, tool, in,
						refusal{blockedText, audit.Refused}, false)
					if s.asked.Load() > 0 || s.charged() != charged {
						t.Errorf("the PDP got %d questions, and %d calls were charged",
							s.asked.Load(), s.charged()-charged)
					}
				})
			})
		}
	}
}

// TestBlockedInTheFile has a server that reads the file itself, whose edits block an organization
// and a member and let them in again.
func TestBlockedInTheFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "switches.json")
		write := func(organizations, blocked string) {
			t.Helper()
			content := `{"changes": true, "organizations": [` + organizations + `], "blocked": ` +
				blocked + `}`
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		const a, b = `"` + orgA + `"`, `"` + orgB + `"`
		write(`"*"`, `{}`)
		s := newSwitched(t)
		s.addWhoami()
		file, err := files.Open(path, s.registry.deps.Logger)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		s.registry.deps.Switches = file
		planned := s.input("apply_data_change")

		answers := func(tool, organization string, in map[string]any, want string) {
			t.Helper()
			in["organization_id"] = organization
			text, failed := s.call(tool, in)
			if failed != (want != "") || !strings.Contains(text, want) {
				t.Errorf("%s in %s answers %q, want %q", tool, organization, text, want)
			}
		}
		role := planIn("get_role", `{"role_id": "editor"}`)
		for _, tt := range []struct{ organizations, blocked, a, b string }{
			{`"*"`, `{}`, "", ""},
			{`"*"`, `{"organizations": [` + a + `]}`, textNotServed, ""},
			{a + ", " + b, `{"organizations": [` + a + `]}`, textNotServed, ""},
			{`"*"`, `{"organizations": [` + a + `, ` + b + `]}`, textNotServed, textNotServed},
			{`"*"`, `{"members": ["dana"]}`, blockedText, blockedText},
			{`"*"`, `{"members": ["eve"]}`, "", ""},
			{`"*"`, `{"members": ["` + memberID + `"]}`, blockedText, blockedText},
			{`"*"`, `{"members": ["` + noamID + `"]}`, "", ""},
			// Blocked goes before an organization that is not served.
			{b, `{"members": ["{` + memberID + `}"]}`, blockedText, blockedText},
			{a + ", " + b, `{}`, "", ""},
		} {
			write(tt.organizations, tt.blocked)
			time.Sleep(10 * time.Second)
			synctest.Wait()
			answers(toolRead, orgA, role, tt.a)
			answers(toolRead, orgB, role, tt.b)
			if tt.a != "" {
				s.permit.sent()
				answers("apply_data_change", orgA, planned, tt.a)
				if _, written := s.permit.sent(); len(written) > 0 || s.made.count() > 0 {
					t.Errorf("it wrote %q and claimed %d plans", written, s.made.count())
				}
			}
			// whoami still answers a member of an organization that is blocked.
			text, failed := s.call("whoami", map[string]any{"organization_id": orgA})
			if failed != (tt.a == blockedText) ||
				strings.Contains(text, noteNotServed) != (tt.a == textNotServed) {
				t.Errorf("with %s whoami answers %q", tt.blocked, text)
			}
		}
		answers("apply_data_change", orgA, planned, "")
	})
}

// twoFiles are pairs of files of which neither allows Dana to change something in the organization
// A. A mix of the two would.
var twoFiles = map[string]struct {
	before, after edit
	// want is what an apply answers when the second file takes the place of the first right after
	// the first answer of its last check.
	want string
}{
	"changes, then the organization": {
		edit{turned{false, []string{orgA}}, ""},
		edit{turned{true, []string{orgB}}, ""},
		textNotServed,
	},
	"changes, then the login": {
		edit{turned{false, []string{orgA}}, ""}, edit{allOn, "dana"}, blockedText,
	},
	"the organization, then the person": {
		edit{turned{true, []string{orgB}}, ""}, edit{allOn, memberID}, blockedText,
	},
	"the login, then changes": {
		edit{allOn, "dana"}, edit{turned{false, []string{orgA}}, ""}, textChangesOff,
	},
	"the person, then the organization": {
		edit{allOn, memberID}, edit{turned{true, []string{orgB}}, ""}, textNotServed,
	},
	"the person, then changes": {
		edit{allOn, memberID}, edit{turned{false, []string{orgA}}, ""}, textChangesOff,
	},
}

// TestNoChangeBetweenTwoFiles has the last check before the write while one file takes the place of
// another.
func TestNoChangeBetweenTwoFiles(t *testing.T) {
	t.Parallel()
	for name, tt := range twoFiles {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				in := s.input("apply_data_change")
				s.beforeConfirm(func() { s.replace(tt.before, tt.after, 1) })
				wantRefusal(t, s.bench, s.permit, s.made, "apply_data_change", in,
					refusal{tt.want, audit.Refused}, true)
			})
		})
	}
}

// TestNoPlanBetweenTwoFiles has a plan while one file takes the place of another, after each of the
// questions that the call asks.
func TestNoPlanBetweenTwoFiles(t *testing.T) {
	t.Parallel()
	for name, tt := range twoFiles {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				in := s.input(toolPlan)
				for answers := range 10 {
					s.replace(tt.before, tt.after, answers+1)
					// Which of the reasons it says depends on when the second file arrives.
					wantRefusal(t, s.bench, s.permit, s.made, toolPlan, in,
						refusal{"", audit.Refused}, false)
				}
			})
		})
	}
}

// TestAWriteIsFinished turns everything off once the plan is used up. The write is made, read back
// and recorded as if nothing had happened.
func TestAWriteIsFinished(t *testing.T) {
	t.Parallel()
	for name, hook := range map[string]func(*switched){
		"before it is sent": func(s *switched) {
			s.made.then = func(context.Context) { s.turn(turned{}) }
		},
		"while Permit makes it": func(s *switched) {
			s.permit.write = func(w http.ResponseWriter, _ *http.Request) {
				s.turn(turned{})
				_, _ = io.WriteString(w, `{}`)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newSwitched(t)
				s.permit.then = roleAnswers(aRenamedRole)
				hook(s)
				out := s.apply(s.plan("update_role", rename), rename)
				if len(out.Changes) != 1 || len(out.NotConfirmed) > 0 {
					t.Errorf("the result is %+v", out)
				}
				if _, written := s.permit.sent(); !slices.Equal(written, []string{renamed}) ||
					s.lastRecord()["outcome"] != string(audit.OK) {
					t.Errorf("it wrote %q, and is recorded as %v", written, s.lastRecord())
				}
			})
		})
	}
}

// TestCallsWhileTheFileChanges sends 5 calls in each of 40 seconds to a server that reads the file
// itself. The file changes every 10 seconds, and is read 5 seconds after that. The calls that come
// in the moment in which it is read can get the answer of the state before.
func TestCallsWhileTheFileChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		states := []turned{
			{true, []string{orgA}},
			{false, []string{orgA, orgB}},
			{true, []string{orgB}},
			{false, nil},
			{true, []string{orgA, orgB}},
		}
		path := filepath.Join(t.TempDir(), "switches.json")
		write := func(state turned) {
			t.Helper()
			listed := `"` + strings.Join(state.organizations, `", "`) + `"`
			if state.organizations == nil {
				listed = ""
			}
			content := fmt.Sprintf(`{"changes": %t, "organizations": [%s]}`, state.changes, listed)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write(states[0])
		s := newSwitched(t)
		file, err := files.Open(path, s.registry.deps.Logger)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		s.registry.deps.Switches = file
		// All calls come from one member, who may make fewer.
		s.registry.caller = limits.NewShared("caller", limits.Limit{PerMinute: 6000, Burst: 200},
			nil, s.registry.deps.Logger)
		s.session()

		// answer returns what a call is told in a state: an empty text when it is carried out.
		answer := func(state turned, organization string, changes bool) string {
			switch {
			case !slices.Contains(state.organizations, organization):
				return textNotServed
			case changes && !state.changes:
				return textChangesOff
			}
			return ""
		}
		var wg sync.WaitGroup
		var refused atomic.Int64
		send := func(second int, tool, organization string) {
			in := planIn("get_role", `{"role_id": "editor"}`)
			if tool == toolPlan {
				in = planIn("create_tenant", newTenant)
			}
			in["organization_id"] = organization
			may := []string{answer(states[second/10], organization, tool == toolPlan)}
			if second%10 == 0 && second > 0 {
				may = append(may, answer(states[second/10-1], organization, tool == toolPlan))
			}
			wg.Go(func() {
				time.Sleep(time.Duration(second) * time.Second)
				text, failed := s.call(tool, in)
				got := ""
				if failed {
					got = text
					refused.Add(1)
				}
				if !slices.Contains(may, got) {
					t.Errorf("%s in %s at second %d answers %q", tool, organization, second, text)
				}
			})
		}
		for second := 1; second <= 40; second++ {
			for _, organization := range []string{orgA, orgB} {
				send(second, toolRead, organization)
				send(second, toolPlan, organization)
			}
			send(second, toolRead, orgA)
		}
		time.Sleep(5 * time.Second)
		for _, state := range states[1:] {
			write(state)
			time.Sleep(10 * time.Second)
		}
		wg.Wait()
		if n := len(s.records()); n != 200 || refused.Load() == 0 || refused.Load() == 200 {
			t.Errorf("%d calls are recorded, and %d were refused", n, refused.Load())
		}
	})
}
