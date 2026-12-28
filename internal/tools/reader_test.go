package tools

import (
	"encoding/json"
	"runtime"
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
