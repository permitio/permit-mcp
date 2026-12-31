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
	mu  sync.Mutex
	now turned
	// next, when there is one, takes the place of now after one more answer.
	next *turned
}

// answer returns the state that an answer is of.
func (s *switches) answer() turned {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now
	if s.next != nil {
		s.now, s.next = *s.next, nil
	}
	return now
}

// Changes implements Switches.
func (s *switches) Changes() bool { return s.answer().changes }

// Serves implements Switches.
func (s *switches) Serves(organization uuid.UUID) bool {
	return slices.Contains(s.answer().organizations, organization.String())
}

// MayChange implements Switches.
func (s *switches) MayChange(organization uuid.UUID) bool {
	now := s.answer()
	return now.changes && slices.Contains(now.organizations, organization.String())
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
						refusal{tt.want, audit.Refused}, false)
					if got := s.lastRecord()["organization"]; got != orgA {
						t.Errorf("the record has the organization %v", got)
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

// TestNoChangeBetweenTwoFiles replaces a file that turns changes off by one that lists only another
// organization, right after the first answer of the last check before a write. Neither allows it.
func TestNoChangeBetweenTwoFiles(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newSwitched(t)
		in := s.input("apply_data_change")
		s.beforeConfirm(func() {
			s.turn(turned{false, []string{orgA}})
			s.mu.Lock()
			s.next = &turned{true, []string{orgB}}
			s.mu.Unlock()
		})
		wantRefusal(t, s.bench, s.permit, s.made, "apply_data_change", in,
			refusal{textNotServed, audit.Refused}, true)
	})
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
