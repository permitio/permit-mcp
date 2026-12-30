package tools

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestWeight(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]int64{
		`0`:        1,
		`[0,0]`:    5 + 2*weightOfValue,
		`{"a":0}`:  7 + weightOfObject + weightOfValue,
		`",:[{"`:   6,
		`"\",[{"`:  7,
		`["\\",0]`: 8 + 2*weightOfValue,
	} {
		if got := weight([]byte(text)); got != want {
			t.Errorf("%s weighs %d, want %d", text, got, want)
		}
	}
}

// TestWeightCoversWhatDecodingTakes measures the memory that decoded lists keep. It must not run in
// parallel with other tests, whose memory would count.
func TestWeightCoversWhatDecodingTakes(t *testing.T) {
	for _, item := range []string{
		`0`, `""`, `[]`, `{}`, `[0]`, `{"a":0}`, `{"a":0,"b":{"c":"d"}}`,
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
		if most := weight(text); took[1] <= 0 || took[1] > most {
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
