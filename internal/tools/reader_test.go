package tools

import (
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// TestWeightCoversWhatDecodingTakes measures the memory that decoded lists keep. It must not run in
// parallel with other tests, whose memory would count.
func TestWeightCoversWhatDecodingTakes(t *testing.T) {
	for _, item := range []string{
		`0`, `""`, `[]`, `{}`, `[0]`, `{"a":0}`, `{"a":0,"b":{"c":"d"}}`,
		`[[[[[[[[0]]]]]]]]`, `{"a":{"a":{"a":{"a":{"a":{"a":{}}}}}}}`,
		`"` + strings.Repeat("long ", 100) + `"`, `"` + strings.Repeat(`\u00e9`, 100) + `"`,
	} {
		text := sameItems(item, 2000)
		// An earlier test can still give memory back. That changes one of these at most.
		took := make([]int64, 3)
		for i := range took {
			before := inUse()
			value, err := decode(text)
			if err != nil {
				t.Fatal(err)
			}
			took[i] = inUse() - before
			runtime.KeepAlive(value)
		}
		slices.Sort(took)
		if most := permitapi.Weight(text); took[1] <= 0 || took[1] > most {
			t.Errorf("a list of %s takes %d bytes, and weighs %d", item, took, most)
		}
	}
}

// TestAPlanTakesNoMoreThanItHolds compares the most memory that is in use while a plan is made of a
// long answer with what the plan holds of the budget. It can take a quarter more for a moment. It
// must not run in parallel with other tests, whose memory would count.
func TestAPlanTakesNoMoreThanItHolds(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(5))
	many := func(count int, item func(i int) string) string {
		items := make([]string, count)
		for i := range items {
			items[i] = item(i)
		}
		return strings.Join(items, ",")
	}
	role := func(permission string) planned {
		return roleAnswers(with(t, aRole, map[string]string{
			"permissions": "[" + many(100_000, func(i int) string {
				return fmt.Sprintf(permission, i)
			}) + "]",
		}))
	}
	resource := typeAnswers()
	resource[typeAt] = with(t, aType, map[string]string{
		"actions": "{" + many(60_000, func(i int) string {
			return fmt.Sprintf(`"%x":{"key":"%x"}`, i, i)
		}) + "}",
	})
	for name, tt := range map[string]struct {
		answers              planned
		operation, arguments string
	}{
		"short permissions": {role(`"d:%x"`), "update_role", renaming},
		"long permissions":  {role(`"document:action-%06d"`), "update_role", renaming},
		"another list of permissions": {
			role(`"d:%x"`), "update_role",
			`{"role_id":"editor","body":{"permissions":["doc:read"]}}`,
		},
		"actions": {resource, "update_resource", `{"resource_id":"doc","body":{"name":"Paper"}}`},
	} {
		b, _ := planBench(t, false, tt.answers)
		b.session()
		before, took, held := live(), int64(0), int64(0)
		done := make(chan string, 1)
		go func() {
			text, failed := b.call(toolPlan, planIn(tt.operation, tt.arguments))
			if !failed {
				text = ""
			}
			done <- text
		}()
		for planning := true; planning; {
			select {
			case text := <-done:
				if planning = false; text != "" {
					t.Errorf("%s: it answers %.200s", name, text)
				}
			default:
				took, held = max(took, live()-before), max(held, b.registry.budget.Held())
			}
		}
		t.Logf("%s: it took %d MiB and held %d MiB", name, took>>20, held>>20)
		if took > held*5/4 {
			t.Errorf("%s: it took %d bytes and held %d", name, took, held)
		}
	}
}

// live returns how much memory was in use when the garbage was last collected, which is now.
func live() int64 {
	runtime.GC()
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(sample)
	return int64(sample[0].Value.Uint64()) //nolint:gosec // no test uses so much
}

func sameItems(item string, count int) json.RawMessage {
	return json.RawMessage("[" + strings.Repeat(item+",", count-1) + item + "]")
}

// inUse returns how much memory is in use. What a pool holds goes with the second collection.
func inUse() int64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc) //nolint:gosec // no test uses so much
}
