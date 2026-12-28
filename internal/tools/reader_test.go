package tools

import (
	"encoding/json"
	"runtime"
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
		before := inUse()
		value, err := decode(text)
		if err != nil {
			t.Fatal(err)
		}
		took := inUse() - before
		runtime.KeepAlive(value)
		if most := uint64(weight(text)); took > most { //nolint:gosec // it is never negative
			t.Errorf("a list of %s takes %d bytes, and weighs %d", item, took, most)
		}
	}
}

func sameItems(item string, count int) json.RawMessage {
	return json.RawMessage("[" + strings.Repeat(item+",", count-1) + item + "]")
}

// inUse returns how much memory is in use. What a pool holds goes with the second collection.
func inUse() uint64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}
