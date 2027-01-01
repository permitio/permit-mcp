package tools

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

const (
	noRoom = "This server has no room left for more answers of Permit right now. Try again in 10" +
		" seconds."
	noRoomReason = `"reason":"there is no room in the memory for answers"`
	renaming     = `{"role_id":"editor","body":{"name":"Author"}}`
)

// heavyRole is aRole with free data that weighs as much as that many empty objects.
func heavyRole(t *testing.T, objects int) string {
	t.Helper()
	return with(t, aRole, map[string]string{"attributes": `{"all":[` +
		strings.Repeat("{},", objects-1) + `{}]}`})
}

// crowd has others hold all that is free of a budget, until the function that it returns runs.
func crowd(t *testing.T, budget *limits.Budget, size int64) (leave func()) {
	t.Helper()
	ctx, leave := budget.Begin(t.Context())
	if err := limits.Take(ctx, size-budget.Held()); err != nil {
		t.Error(err)
	}
	return leave
}

func TestBudgetSize(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	for limit, want := range map[int64]int64{
		921 * mib: 921 * mib / 2, math.MaxInt64: 512 * mib, 100 * mib: 416 * mib,
	} {
		if got := budgetSize(limit); got != want {
			t.Errorf("with a limit of %d it is %d, want %d", limit, got, want)
		}
	}
}

// TestTheBudgetIsForTheLimitOfTheProcess must not run in parallel with other tests, as the limit is
// that of the whole process.
func TestTheBudgetIsForTheLimitOfTheProcess(t *testing.T) {
	const limit = 4 << 30
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(limit))
	ctx, end := newBench(t, false, api).registry.budget.Begin(t.Context())
	defer end()
	if err := limits.Take(ctx, limit/2); err != nil {
		t.Errorf("half of the limit: %v", err)
	}
	if err := limits.Take(ctx, 1); !errors.Is(err, limits.ErrNeverFits) {
		t.Errorf("more than half of the limit: %v", err)
	}
}

// TestAPlanHoldsWhatItMakesOfItsAnswers has room for three times what a long answer weighs, and
// then for a little less. A read makes nothing of its answer.
func TestAPlanHoldsWhatItMakesOfItsAnswers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const mib = 1 << 20
		role := heavyRole(t, 50_000)
		weight := permitapi.Weight([]byte(role))
		b, _ := planBench(t, false, roleAnswers(role))
		rename, look := planIn("update_role", renaming), planIn("get_role", `{"role_id":"editor"}`)
		for name, tt := range map[string]struct {
			tool         string
			in           map[string]any
			size, others int64
			want         string
		}{
			// 4 MiB are for the next request, and the other answers weigh less than the last one.
			"a plan":               {toolPlan, rename, 3*weight + 5*mib, 0, ""},
			"a plan with too much": {toolPlan, rename, 3*weight - mib, 0, string(errLongAnswer)},
			"a plan beside others": {toolPlan, rename, 4 * weight, weight + mib, noRoom},
			"a read":               {toolRead, look, weight + 5*mib, 0, ""},
		} {
			b.registry.budget = limits.NewBudget(tt.size)
			leave := crowd(t, b.registry.budget, tt.others)
			text, failed := b.call(tt.tool, tt.in)
			if failed != (tt.want != "") || failed && text != tt.want {
				t.Errorf("%s answers %.200s", name, text)
			}
			leave()
		}
	})
}

// TestTheSmallestBudgetHasRoomForOnePlan plans with one answer that takes most of what a plan may
// take, while as many other reads are under way as there can be.
func TestTheSmallestBudgetHasRoomForOnePlan(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		heavy := with(t, aUser, map[string]string{"attributes": `{"all":[` +
			strings.Repeat("{},", 340_000) + `{}]}`})
		b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			key, found := strings.CutPrefix(r.URL.Path, factsAt+"/users/")
			switch {
			case !found:
				api(w, r)
			case key == "dana":
				_, _ = io.WriteString(w, heavy)
			default:
				time.Sleep(time.Second)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		b.registry.budget = limits.NewBudget(budgetSize(0))
		operations := []string{`{"key":"dana"}`}
		for i := range 3 * maxReads {
			operations = append(operations, `{"key":"user`+strconv.Itoa(i)+`"}`)
		}
		text, failed := b.call(toolPlan, planIn("bulk_replace_users",
			`{"body":{"operations":[`+strings.Join(operations, ",")+`]}}`))
		if failed {
			t.Errorf("it answers %s", text)
		}
	})
}

// TestManyLargeAnswersAtOnce has 20 plans and 20 reads at the same time, with answers of which the
// budget has room for a few only. Those of the Permit API take a second each. The calls begin a
// millisecond apart. Those that hold some room wait for each other, and in simulated time the waits
// of calls that began together also end together, so that by chance all of them were refused.
func TestManyLargeAnswersAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const size = 32 << 20
		answers := roleAnswers(heavyRole(t, 20_000))
		var b *bench
		b = writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			answer, found := answers[r.URL.Path]
			if !found {
				api(w, r)
				return
			}
			if held := b.registry.budget.Held(); held > size {
				t.Errorf("%d of %d bytes are taken", held, size)
			}
			time.Sleep(time.Second)
			_, _ = io.WriteString(w, answer)
		})
		b.registry.budget = limits.NewBudget(size)
		b.registry.caller = limits.NewShared("caller",
			limits.Limit{PerMinute: 600, Burst: 100}, nil, b.registry.deps.Logger)
		b.session()
		var (
			calls         sync.WaitGroup
			mu            sync.Mutex
			done, refused int
		)
		for i := range 40 {
			calls.Go(func() {
				time.Sleep(time.Duration(i) * time.Millisecond)
				tool, in := toolPlan, planIn("update_role", renaming)
				if i%2 == 0 {
					tool, in = toolRead, planIn("get_role", `{"role_id":"editor"}`)
				}
				text, failed := b.call(tool, in)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case !failed:
					done++
				case text == noRoom:
					refused++
				default:
					t.Errorf("%s answers %s", tool, text)
				}
			})
		}
		calls.Wait()
		if done == 0 || refused == 0 || done+refused != 40 {
			t.Errorf("%d calls ended well, and %d found no room", done, refused)
		}
		if held := b.registry.budget.Held(); held != 0 {
			t.Errorf("%d bytes are taken after all calls", held)
		}
	})
}

func TestAToolThatPanicsGivesBackItsRoom(t *testing.T) {
	t.Parallel()
	b := newBench(t, false, api)
	add(b.registry, planted(func(ctx context.Context, _ *call, _ input) (output, error) {
		if err := limits.Take(ctx, 1); err != nil || b.registry.budget.Held() != 1 {
			t.Errorf("it took %d bytes: %v", b.registry.budget.Held(), err)
		}
		panic("planted")
	}))
	if text, failed := b.call("planted", input{}); !failed {
		t.Errorf("it answers %s", text)
	}
	if held := b.registry.budget.Held(); held != 0 {
		t.Errorf("it left %d bytes taken", held)
	}
}

// TestACallCountsForItsOrganization has two calls in one organization want more together than it
// may hold.
func TestACallCountsForItsOrganization(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, false, api)
		b.registry.budget = limits.NewBudget(100 << 20)
		add(b.registry, planted(func(ctx context.Context, c *call, in input) (output, error) {
			if _, err := c.open(ctx, in.Organization); err != nil {
				return output{}, err
			}
			defer time.Sleep(time.Minute)
			return output{}, limits.Take(ctx, 45<<20)
		}))
		b.session()
		var calls sync.WaitGroup
		for _, tt := range []struct{ organization, want string }{
			{orgA, `{"text":""}`}, {orgA, noRoom}, {orgB, `{"text":""}`},
		} {
			calls.Go(func() {
				if text, _ := b.call("planted", input{tt.organization}); text != tt.want {
					t.Errorf("a call in %s answers %s, want %s", tt.organization, text, tt.want)
				}
			})
			time.Sleep(5 * time.Second)
		}
		calls.Wait()
	})
}

// TestNoRoomIsNoFailure has each kind of call find no room, and then find some.
func TestNoRoomIsNoFailure(t *testing.T) {
	t.Parallel()
	for tool, in := range map[string]map[string]any{
		toolRead: planIn("get_role", `{"role_id":"editor"}`),
		toolPlan: planIn("update_role", renaming),
	} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
					if answer, found := roleAnswers(aRole)[r.URL.Path]; found {
						_, _ = io.WriteString(w, answer)
						return
					}
					api(w, r)
				})
				b.registry.budget = limits.NewBudget(maxWeight)
				leave := crowd(t, b.registry.budget, maxWeight)
				if text, failed := b.call(tool, in); !failed || text != noRoom {
					t.Errorf("without room it answers %s", text)
				}
				if got := b.lastRecord()["outcome"]; got != string(audit.Limited) {
					t.Errorf("it is recorded as %v", got)
				}
				if !strings.Contains(b.logs.String(), noRoomReason) {
					t.Errorf("the log does not say why:\n%s", b.logs)
				}
				leave()
				if text, failed := b.call(tool, in); failed {
					t.Errorf("with room it answers %s", text)
				}
			})
		})
	}
}

// TestACallCanceledWhileItWaitsForRoom is no call that the server refused.
func TestACallCanceledWhileItWaitsForRoom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, _ := planBench(t, false, roleAnswers(aRole))
		b.registry.budget = limits.NewBudget(maxWeight)
		defer crowd(t, b.registry.budget, maxWeight)()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := b.session().CallTool(ctx, &mcp.CallToolParams{
			Name: toolRead, Arguments: planIn("get_role", `{"role_id":"editor"}`),
		}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v", err)
		}
		synctest.Wait()
		if got := b.lastRecord()["outcome"]; got != string(audit.Canceled) {
			t.Errorf("it is recorded as %v", got)
		}
		if strings.Contains(b.logs.String(), `"a tool call failed"`) {
			t.Errorf("the log calls it a failure:\n%s", b.logs)
		}
	})
}

// TestNoRoomBeforeAWriteKeepsThePlan has no room at the last moment at which a call can be refused.
func TestNoRoomBeforeAWriteKeepsThePlan(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: roleAnswers(aRole)}
		b, made := applyBench(t, p)
		b.registry.budget = limits.NewBudget(maxWeight)
		planned := b.plan("update_role", renaming)
		// With 6 MiB there is room for the answer to the write, and for no read beside it.
		for name, free := range map[string]int64{
			"for the answer to the write": 3 << 20, "for the state": 6 << 20,
		} {
			leave := crowd(t, b.registry.budget, maxWeight-free)
			text, failed := b.call(planned.ApplyWith, applyIn(planned, renaming))
			if !failed || text != noRoom || b.lastRecord()["outcome"] != string(audit.Limited) {
				t.Errorf("without room %s it is %v: %s", name, b.lastRecord()["outcome"], text)
			}
			leave()
		}
		if _, writes := p.sent(); len(writes) > 0 || made.count() > 0 {
			t.Errorf("it wrote %q and claimed %d plans", writes, made.count())
		}
		b.apply(planned, renaming)
		if _, writes := p.sent(); len(writes) != 1 {
			t.Errorf("then it wrote %q", writes)
		}
	})
}

// onceReading has f run while the first request for path is under way.
func onceReading(p *permit, path string, f func()) http.RoundTripper {
	var once sync.Once
	return hooked{inProcess{p}, func(r *http.Request) *http.Response {
		if byKeys.Replace(r.URL.Path) == path {
			once.Do(f)
		}
		return nil
	}}
}

// TestAnApplyHasItsRoomBeforeTheState has others take the room while the state is read, but for
// that of one more request. A wait for room after it would leave time for another change.
func TestAnApplyHasItsRoomBeforeTheState(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: roleAnswers(aRole)}
		b, _ := applyBench(t, p)
		b.registry.budget = limits.NewBudget(maxWeight)
		planned := b.plan("update_role", renaming)
		b.through(subjects{}, onceReading(p, schemaAt+"/roles/editor", func() {
			// The read gives back nearly 4 MiB when it ends.
			t.Cleanup(crowd(t, b.registry.budget, maxWeight-1<<20))
		}))
		start := time.Now()
		b.apply(planned, renaming)
		if waited := time.Since(start); waited > 0 {
			t.Errorf("it waited %v for room", waited)
		}
	})
}

// TestChangesTurnedOffWhileAnApplyWaits has the last wait for room before the write, which is that
// of Confirm, end after the changes were turned off.
func TestChangesTurnedOffWhileAnApplyWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newSwitched(t)
		s.registry.budget = limits.NewBudget(maxWeight)
		in := s.input("apply_data_change")
		s.through(subjects{}, onceReading(s.permit, factsAt+"/tenants/acme", func() {
			// The others get their room when the read gives back its own. That leaves a byte less
			// than the next request needs.
			others, leave := s.registry.budget.Begin(t.Context())
			go func() {
				if err := limits.Take(others, maxWeight-s.registry.budget.Held()+1); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Second)
				s.turn(turned{false, []string{orgA}})
				leave()
			}()
			synctest.Wait()
		}))
		start := time.Now()
		wantRefusal(t, s.bench, s.permit, s.made, "apply_data_change", in,
			refusal{textChangesOff, audit.Refused}, true)
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("it waited %v", waited)
		}
		s.turn(allOn)
		text, failed := s.call("apply_data_change", in)
		if _, written := s.permit.sent(); failed || len(written) != 1 || s.made.count() != 1 {
			t.Errorf("once all is on again it answers %q; it wrote %q and claimed %d plans",
				text, written, s.made.count())
		}
	})
}

// TestNoRoomAfterAWriteIsNoRefusal has others take all of the budget while the write is under way.
func TestNoRoomAfterAWriteIsNoRefusal(t *testing.T) {
	t.Parallel()
	const many = `{"body":{"operations":[{"key":"a"},{"key":"b"}]}}`
	for operation, tt := range map[string]struct {
		arguments string
		now       planned
		items     []int
	}{
		"update_role":       {renaming, roleAnswers(aRole), nil},
		"bulk_create_users": {many, planned{}, []int{0, 1}},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := &permit{now: tt.now}
				b, _ := applyBench(t, p)
				b.registry.budget = limits.NewBudget(maxWeight)
				p.write = func(w http.ResponseWriter, _ *http.Request) {
					//nolint:contextcheck // The others keep their room when this request has ended.
					t.Cleanup(crowd(t, b.registry.budget, maxWeight))
					_, _ = io.WriteString(w, `{}`)
				}
				planned := b.plan(operation, tt.arguments)
				p.sent()
				start := time.Now()
				out := b.apply(planned, tt.arguments)
				if waited := time.Since(start); waited != 3*time.Second {
					t.Errorf("it waited %v for room", waited)
				}
				if got := b.lastRecord()["outcome"]; got != string(audit.OK) {
					t.Errorf("it is recorded as %v", got)
				}
				if _, writes := p.sent(); len(writes) != 1 {
					t.Errorf("it wrote %q", writes)
				}
				want := noteNotReadBack
				if tt.items != nil {
					want = noteItemsNotConfirmed
				}
				if !strings.Contains(out.Note, want) || len(out.Changes) > 0 ||
					!slices.Equal(out.ItemsNotConfirmed, tt.items) {
					t.Errorf("it answers %+v", out)
				}
			})
		})
	}
}

// TestNoRoomIsNoDenial has the room go when the server has the key for its question to the PDP.
func TestNoRoomIsNoDenial(t *testing.T) {
	t.Parallel()
	const want = "This server has no room left for the answer of the PDP right now, so there is " +
		"no decision: this is not a denial. Try again in 10 seconds."
	for tool, arguments := range decisionTools() {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				d := newDecisions(t, false)
				d.registry.budget = limits.NewBudget(maxWeight)
				key := d.keyOf
				d.keyOf = func(token, environment string) string {
					t.Cleanup(crowd(t, d.registry.budget, maxWeight))
					return key(token, environment)
				}
				if text, failed := d.call(tool, arguments); !failed || text != want {
					t.Errorf("it answers %s", text)
				}
				if got := d.outcome(); got != string(audit.Limited) {
					t.Errorf("it is recorded as %v", got)
				}
				if asked := d.sent(); len(asked) > 0 {
					t.Errorf("it asked the PDP %v", asked)
				}
				// The PDP is not to blame.
				if !strings.Contains(d.logs.String(), noRoomReason) {
					t.Errorf("the log does not say why:\n%s", d.logs)
				}
			})
		})
	}
}
