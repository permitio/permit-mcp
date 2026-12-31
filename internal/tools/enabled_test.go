package tools

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// The texts about an organization that has MCP turned off. The guide has them, and others look for
// them.
const (
	mcpOffText = "MCP is turned off for this organization, and this call did nothing. An owner" +
		" can turn it on in Permit, under Settings, MCP. Tell the person, and do not call again" +
		" for this organization until they say that it is on."
	mcpOffNote = "MCP is turned off for this organization. An owner can turn it on in Permit," +
		" under Settings, MCP."
)

// The end of what Permit says of an organization, with the switch of MCP.
const (
	endOn  = `, "mcp_enabled": true}`
	endOff = `, "mcp_enabled": false}`
)

// notOn are the other ends that count as off.
var notOn = map[string]string{
	"off": endOff, "no field": `}`, "null": `, "mcp_enabled": null}`,
}

// owner is an owner at Permit, who turns MCP on and off in the organizations A and B.
type owner struct {
	mu sync.Mutex
	// ends has the end of the answer about each organization, by its id.
	ends map[string]string
	// asked counts how often Permit was asked for the active organization, and first runs before
	// each of these answers.
	asked int
	first func(asked int)
}

func (o *owner) turn(organization, end string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ends[organization] = end
}

// answer answers what the owner decides, and nothing else.
func (o *owner) answer(r *http.Request) *http.Response {
	if r.URL.Path != "/v2/orgs/active/org" {
		return nil
	}
	o.mu.Lock()
	o.asked++
	asked, first := o.asked, o.first
	o.mu.Unlock()
	if first != nil {
		first(asked)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	id := r.Header.Get("X-Permit-Active-Org-Id")
	return answered(http.StatusOK, "", `{"id": "`+id+`", "key": "k", "name": "n"`+o.ends[id])
}

// reset has first run before the answers that come from now on.
func (o *owner) reset(first func(asked int)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked, o.first = 0, first
}

// newEnabled is a server that works only where MCP is on, which it is in both organizations.
func newEnabled(t *testing.T) (*switched, *owner) {
	t.Helper()
	s := newSwitched(t)
	s.turn(turned{true, []string{orgA, orgB}})
	s.registry.deps.RequireEnabled = true
	o := &owner{ends: map[string]string{orgA: endOn, orgB: endOn}}
	s.through(subjects{}, hooked{inProcess{s.permit}, o.answer})
	return s, o
}

// inOrganization are all tools that work in an organization.
func inOrganization() []string {
	return slices.Concat(slices.Collect(maps.Keys(decisionTools())),
		slices.Collect(maps.Keys(tierWrites)), []string{toolRead, toolPlan})
}

// TestMCPIsOff turns MCP off before a call of each tool that works in an organization, for an apply
// between it and its plan, and on again after it.
func TestMCPIsOff(t *testing.T) {
	t.Parallel()
	for _, tool := range inOrganization() {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s, o := newEnabled(t)
				in := s.input(tool)
				charged := s.charged()
				for name, end := range notOn {
					o.turn(orgA, end)
					o.reset(nil)
					wantRefusal(t, s.bench, s.permit, s.made, tool, in,
						refusal{refusedBy(tool, mcpOffText), audit.Refused}, false)
					record := s.lastRecord()
					if record["organization"] != orgA || record["member_id"] != memberID {
						t.Errorf("%s: the record is %v", name, record)
					}
					if o.asked != 1 {
						t.Errorf("%s: Permit was asked for it %d times", name, o.asked)
					}
				}
				if s.asked.Load() > 0 || len(*s.questions) > 0 || s.charged() != charged {
					t.Errorf("the PDP got %d questions, the person %d, and %d calls were charged",
						s.asked.Load(), len(*s.questions), s.charged()-charged)
				}

				// It counts from the next call.
				o.turn(orgA, endOn)
				if text, failed := s.call(tool, in); failed {
					t.Errorf("once MCP is on again it answers %q", text)
				}
			})
		})
	}
}

// TestMCPIsOffInOneOfTwo has a member of two organizations, who got in because of the one that has
// MCP on. The switch does not choose for them.
func TestMCPIsOffInOneOfTwo(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		_, choose := explain(new(permitapi.ChooseOrganizationError), false)
		s, o := newEnabled(t)
		for on, off := range map[string]string{orgA: orgB, orgB: orgA} {
			o.turn(on, endOn)
			o.turn(off, endOff)
			for _, tool := range []string{toolRead, toolPlan} {
				in := s.input(tool)
				in["organization_id"] = off
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{mcpOffText, audit.Refused}, false)
				in["organization_id"] = on
				if text, failed := s.call(tool, in); failed || !strings.Contains(text, on) {
					t.Errorf("%s where MCP is on answers %q", tool, text)
				}
				delete(in, "organization_id")
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{choose, audit.InvalidInput}, false)
			}
		}
	})
}

// unreadable are answers that do not say whether MCP is on.
var unreadable = map[string]string{
	"a text":   `, "mcp_enabled": "true"}`,
	"a number": `, "mcp_enabled": 1}`,
	"cut off":  `, "mcp_enabled": true`,
}

// unreachable is how a tool refuses after such an answer.
var unreachable = refusal{"Permit cannot be reached at the moment.", audit.Unavailable}

// TestTheSwitchOfMCPCannotBeRead has no tool do anything then.
func TestTheSwitchOfMCPCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, tool := range inOrganization() {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s, o := newEnabled(t)
				in := s.input(tool)
				for name, end := range unreadable {
					o.turn(orgA, end)
					wantRefusal(t, s.bench, s.permit, s.made, tool, in, unreachable, false)
					if s.asked.Load() > 0 {
						t.Errorf("%s: the PDP got %d questions", name, s.asked.Load())
					}
				}
			})
		})
	}
}

// TestMCPTurnedOffDuringAnApply turns MCP off right before the last answer of Permit that comes
// before the claim. Nothing is written, and the plan works once MCP is on again.
func TestMCPTurnedOffDuringAnApply(t *testing.T) {
	t.Parallel()
	ends := map[string]refusal{}
	for name := range notOn {
		ends[name] = refusal{mcpOffText, audit.Refused}
	}
	for name := range unreadable {
		ends[name] = unreachable
	}
	for name, want := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				end, off := notOn[name]
				if !off {
					end = unreadable[name]
				}
				s, o := newEnabled(t)
				in := s.input("apply_data_change")
				// The first of these answers opens the session, and the second is that of Confirm.
				o.reset(func(asked int) {
					if asked == 2 {
						o.turn(orgA, end)
					}
				})
				wantRefusal(t, s.bench, s.permit, s.made, "apply_data_change", in, want, true)
				if o.asked != 2 {
					t.Errorf("Permit was asked for the organization %d times", o.asked)
				}

				o.reset(nil)
				o.turn(orgA, endOn)
				text, failed := s.call("apply_data_change", in)
				if _, written := s.permit.sent(); failed || len(written) != 1 ||
					s.made.count() != 1 {
					t.Errorf("once MCP is on again it answers %q; it wrote %q and claimed %d plans",
						text, written, s.made.count())
				}
			})
		})
	}
}

// TestTheFirstReasonIsTold has several switches off at once, before a plan, before an apply and in
// the middle of one. The caller is told of the first one: they are blocked, the organization is not
// served, MCP is off, changes are off.
func TestTheFirstReasonIsTold(t *testing.T) {
	t.Parallel()
	both := []string{orgA, orgB}
	for name, tt := range map[string]struct {
		blocked string
		to      turned
		want    string
	}{
		"blocked by the login": {"dana", turned{}, blockedText},
		"blocked by the id":    {memberID, turned{}, blockedText},
		"not served":           {"", turned{false, []string{orgB}}, textNotServed},
		"MCP is off":           {"", turned{false, both}, mcpOffText},
		"only MCP is off":      {"", turned{true, both}, mcpOffText},
	} {
		for when, tool := range map[string]string{
			"before a plan": toolPlan, "before an apply": "apply_data_change",
			"during an apply": "apply_data_change",
		} {
			t.Run(name+", "+when, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s, o := newEnabled(t)
					in, during := s.input(tool), when == "during an apply"
					off := func() {
						s.block(tt.blocked)
						s.turn(tt.to)
						o.turn(orgA, endOff)
					}
					if during {
						o.reset(func(asked int) {
							if asked == 2 {
								off()
							}
						})
					} else {
						off()
					}
					wantRefusal(t, s.bench, s.permit, s.made, tool, in,
						refusal{tt.want, audit.Refused}, during)
				})
			})
		}
	}
}

// TestWithoutTheScopeMCPIsNotAskedFor has a caller who may only read. Permit is asked nothing
// before they have the scope, so they do not hear of MCP yet.
func TestWithoutTheScopeMCPIsNotAskedFor(t *testing.T) {
	t.Parallel()
	for _, tool := range append(slices.Collect(maps.Keys(tierWrites)), toolPlan) {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s, o := newEnabled(t)
				in := s.input(tool)
				o.turn(orgA, endOff)
				o.reset(nil)
				s.caller = member("dana", oauth.ScopeRead)
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{"permit:", audit.MissingScope}, false)
				s.turn(turned{false, []string{orgA, orgB}})
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{textChangesOff, audit.Refused}, false)
				if o.asked != 0 {
					t.Errorf("Permit was asked for the organization %d times", o.asked)
				}
			})
		})
	}
}

// TestMCPNeedNotBeOn has a server without the setting, for which the switch changes nothing.
func TestMCPNeedNotBeOn(t *testing.T) {
	t.Parallel()
	for _, tool := range inOrganization() {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s, o := newEnabled(t)
				s.registry.deps.RequireEnabled = false
				o.turn(orgA, endOff)
				if text, failed := s.call(tool, s.input(tool)); failed {
					t.Errorf("it answers %q", text)
				}
			})
		})
	}
}

// whoamiWhereMCPIsOn calls whoami on a server that works only where MCP is on.
func whoamiWhereMCPIsOn(t *testing.T, a *account, arguments any) (map[string]any, *bench) {
	t.Helper()
	b := newBench(t, false, a.ServeHTTP)
	b.registry.deps.RequireEnabled = true
	result, text := b.whoami(arguments)
	if result == nil {
		t.Fatalf("whoami fails: %s", text)
	}
	return result, b
}

// switchesOf returns what a result of whoami says of MCP in each organization: nil when it has no
// such field.
func switchesOf(result map[string]any) map[string]any {
	found := map[string]any{}
	organizations, _ := result["organizations"].([]any)
	for _, one := range organizations {
		organization, _ := one.(map[string]any)
		id, _ := organization["id"].(string)
		found[id] = organization["mcp_enabled"]
	}
	return found
}

// TestWhoamiWhereMCPIsOff checks that whoami still says who the caller is and which of their
// organizations have MCP on, and that it reads nothing in one where it is off.
func TestWhoamiWhereMCPIsOff(t *testing.T) {
	t.Parallel()
	for name, end := range notOn {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				a := twoOrganizations()
				a.ends = map[string]string{orgA: endOn, orgB: end}
				want := map[string]any{orgA: true, orgB: false}

				result, b := whoamiWhereMCPIsOn(t, a, map[string]any{"organization_id": orgB})
				expect(t, result, map[string]string{
					"member": danaAsMember, "organization_id": `null`, "projects": `null`,
					"note": `"` + mcpOffNote + `"`,
				})
				if got := switchesOf(result); !maps.Equal(got, want) {
					t.Errorf("it says %v of MCP", got)
				}
				// The member, the organization and the list of them.
				if got := a.requests.Load(); got != 3 {
					t.Errorf("%d requests", got)
				}
				if got := b.lastRecord(); got["outcome"] != "ok" || got["organization"] != orgB {
					t.Errorf("the record is %v", got)
				}

				result, _ = whoamiWhereMCPIsOn(t, a, map[string]any{"organization_id": orgA})
				projects, _ := result["projects"].([]any)
				if got := switchesOf(result); !maps.Equal(got, want) || len(projects) != 2 ||
					result["note"] != nil {
					t.Errorf("where MCP is on it says %v", result)
				}

				// The one that has MCP on is not chosen for them.
				result, _ = whoamiWhereMCPIsOn(t, a, struct{}{})
				if got := switchesOf(result); !maps.Equal(got, want) ||
					result["note"] != noteChoose {
					t.Errorf("without an organization it says %v", result)
				}

				// A server without the setting says nothing of it.
				result, text := ask(t, a, false, map[string]any{"organization_id": orgB})
				if strings.Contains(text, "mcp") || strings.Contains(text, "MCP") ||
					result["organization_id"] != orgB {
					t.Errorf("without the setting it says %s", text)
				}
			})
		})
	}
}

// TestNoToolButWhoamiWorksForASuperuserWhereMCPIsOff has a superuser, for whom the switch in the
// result comes from the answer about each organization.
func TestNoToolButWhoamiWorksForASuperuserWhereMCPIsOff(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]string{
		"on": endOn, "off": endOff, "no field": notOn["no field"],
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				a := &account{
					me: strings.Replace(meWith(grantOf("org", "read", orgA, "", "")),
						`"is_superuser": false`, `"is_superuser": true`, 1),
					projects: map[string][]string{orgA: {projectA}},
					ends:     map[string]string{orgA: end},
				}
				result, b := whoamiWhereMCPIsOn(t, a, struct{}{})
				on := name == "on"
				if got := switchesOf(result); !maps.Equal(got, map[string]any{orgA: on}) ||
					(result["projects"] != nil) != on || (result["note"] == mcpOffNote) == on {
					t.Errorf("it says %v", result)
				}
				if got := a.listed.Load(); got != 0 {
					t.Errorf("Permit was asked %d times for all organizations there are", got)
				}
				add(b.registry, planted(opens))
				if text, failed := b.call("planted", input{}); failed == on ||
					!on && text != mcpOffText {
					t.Errorf("another tool answers %q", text)
				}
			})
		})
	}
}

// TestWhoamiLeavesOutTheSwitchThatItDoesNotKnow has organizations of which the server has only the
// id: those of a superuser that it does not look up, and one in which a member has no access.
func TestWhoamiLeavesOutTheSwitchThatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const lookedUp = 20
		var grants, ids []string
		for i := range lookedUp + 2 {
			ids = append(ids, fmt.Sprintf("%08x-0000-4000-8000-000000000000", i+1))
			grants = append(grants, grantOf("org", "read", ids[i], "", ""))
		}
		b := newBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			id, one := strings.CutPrefix(r.URL.Path, "/v2/orgs/")
			switch {
			case r.URL.Path == "/v2/members/me":
				_, _ = io.WriteString(w, strings.Replace(meWith(grants...),
					`"is_superuser": false`, `"is_superuser": true`, 1))
			case one:
				//nolint:gosec // G705: a test reads it, not a browser.
				_, _ = fmt.Fprintf(w, `{"id": %q, "key": "k", "name": "n"%s`, id, endOn)
			default:
				http.NotFound(w, r)
			}
		})
		b.registry.deps.RequireEnabled = true
		result, _ := b.whoami(struct{}{})
		got := switchesOf(result)
		for i, id := range ids {
			value, there := got[id]
			if !there || i < lookedUp && value != true || i >= lookedUp && value != nil {
				t.Errorf("organization %d has %v (there: %t)", i, value, there)
			}
		}

		a := &account{
			me: meWith(
				grantOf("org", "read", orgA, "", ""), grantOf("org", "no_access", orgB, "", "")),
			organizations: "a", ends: map[string]string{orgA: endOn},
		}
		result, _ = whoamiWhereMCPIsOn(t, a, struct{}{})
		if got := switchesOf(result); !maps.Equal(got, map[string]any{orgA: true, orgB: nil}) {
			t.Errorf("with no access to the second one it says %v", got)
		}
	})
}

// TestNoToolTurnsMCPOn has a catalog with the operations of the switch, about which the only
// entries that a catalog takes are those that do not offer them.
func TestNoToolTurnsMCPOn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, _ := newEnabled(t)
		file := catalog.File{Operations: []catalog.Definition{
			{ID: "get_organization_mcp", Method: http.MethodGet, Path: "/v2/orgs/{org_id}/mcp"},
			{ID: "set_organization_mcp", Method: http.MethodPut, Path: "/v2/orgs/{org_id}/mcp"},
		}}
		c, err := catalog.New(file, map[string]catalog.Entry{
			"get_organization_mcp": {Tier: catalog.TierRead, Reason: "a test"},
			"set_organization_mcp": {Tier: catalog.TierAdmin, Reason: "a test"},
		})
		if err != nil {
			t.Fatal(err)
		}
		s.registry.deps.Catalog = c
		add(s.registry, searchOperations())
		add(s.registry, describeOperation())
		for _, query := range []string{"mcp", "set organization mcp", "/v2/orgs/{org_id}/mcp"} {
			if ids, _ := search(t, s.bench, query); len(ids) > 0 {
				t.Errorf("%q finds %q", query, ids)
			}
		}
		const unknown = "There is no operation with this id."
		for _, operation := range []string{"get_organization_mcp", "set_organization_mcp"} {
			in := map[string]any{
				"operation": operation, "organization_id": orgA,
				"arguments": map[string]any{"body": map[string]any{"enabled": true}},
			}
			for _, tool := range []string{toolRead, toolPlan} {
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{unknown, audit.InvalidInput}, false)
			}
			in["plan_id"] = "planted"
			for tool := range tierWrites {
				wantRefusal(t, s.bench, s.permit, s.made, tool, in,
					refusal{unknown, audit.InvalidInput}, false)
			}
			text, failed := s.call("describe_operation", map[string]any{"operation": operation})
			if !failed || !strings.Contains(text, unknown) {
				t.Errorf("describe_operation answers %q", text)
			}
		}
	})
}
