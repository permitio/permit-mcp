package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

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

// TestACallTakesNoMoreThanItHolds compares the most memory that is in use while a plan is made of a
// long answer, or one is read, with what the call holds of the budget. It measures in a process of
// its own, which stops while its garbage is collected. A collector that works beside the program
// counts all that is made meanwhile as in use, and on a busy computer that can be more than the
// plan itself.
func TestACallTakesNoMoreThanItHolds(t *testing.T) {
	const stops = "GODEBUG=gcstoptheworld=1"
	if !slices.Contains(os.Environ(), stops) {
		//nolint:gosec // G702: the test binary runs itself.
		cmd := exec.CommandContext(t.Context(), os.Args[0],
			"-test.v", "-test.timeout=2m", "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), stops)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Error(err)
		}
		return
	}
	// It collects whenever the memory in use has grown by a twentieth. With one processor, the
	// loop below gets its turn after nearly every collection, however busy the computer is.
	debug.SetGCPercent(5)
	runtime.GOMAXPROCS(1)
	many := func(count int, item func(i int) string) string {
		items := make([]string, count)
		for i := range items {
			items[i] = item(i)
		}
		return strings.Join(items, ",")
	}
	role := func(permission string) planned {
		return roleAnswers(with(t, aRole, map[string]string{
			"permissions": "[" + many(25_000, func(i int) string {
				return fmt.Sprintf(permission, i)
			}) + "]",
		}))
	}
	resource := typeAnswers()
	resource[typeAt] = with(t, aType, map[string]string{
		"actions": "{" + many(15_000, func(i int) string {
			return fmt.Sprintf(`"%x":{"key":"%x"}`, i, i)
		}) + "}",
	})
	// Each of these takes 6 bytes where the server writes it as JSON.
	escaped := func(character string) planned {
		return roleAnswers(strings.Replace(aRole, `"Editor"`,
			`"`+strings.Repeat(character, 2_000_000/len(character))+`"`, 1))
	}
	const look = `{"role_id":"editor"}`
	for name, tt := range map[string]struct {
		answers              planned
		operation, arguments string
	}{
		"a read of a long text":     {escaped("a"), "get_role", look},
		"a read of signs":           {escaped("<"), "get_role", look},
		"a read of line separators": {escaped("\u2028"), "get_role", look},
		"short permissions":         {role(`"d:%x"`), "update_role", renaming},
		"long permissions":          {role(`"document:action-%06d"`), "update_role", renaming},
		"another list of permissions": {
			role(`"d:%x"`), "update_role",
			`{"role_id":"editor","body":{"permissions":["doc:read"]}}`,
		},
		"actions": {resource, "update_resource", `{"resource_id":"doc","body":{"name":"Paper"}}`},
	} {
		synctest.Test(t, func(t *testing.T) {
			b, _ := planBench(t, false, tt.answers)
			b.session()
			runtime.GC()
			before, took, held := live(), int64(0), int64(0)
			for _, answer := range tt.answers {
				// The loop below can miss the moment at which it holds this.
				held = max(held, permitapi.Weight([]byte(answer)))
			}
			done := make(chan string, 1)
			go func() {
				tool := toolPlan
				if tt.arguments == look {
					tool = toolRead
				}
				text, failed := b.call(tool, planIn(tt.operation, tt.arguments))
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
					runtime.Gosched()
				}
			}
			t.Logf("%s: it took %d KiB and held %d KiB", name, took>>10, held>>10)
			most := held
			if tt.arguments == look {
				most += held / 6 // A buffer that doubles: see permitapi.Weight.
			}
			if took > most {
				t.Errorf("%s: it took %d bytes and held %d", name, took, held)
			}
		})
	}
}

// live returns how much memory was in use when the garbage was last collected.
func live() int64 {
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
