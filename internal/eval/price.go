package eval

import (
	"maps"
	"math"
	"slices"
)

// price is what a model costs, in USD per million tokens, for a request that has at most upTo
// tokens of input. cacheWrite is that of the 5-minute cache.
type price struct {
	upTo                                 int
	input, cacheWrite, cacheRead, output float64
}

// prices are from platform.claude.com/docs/en/about-claude/pricing, read on 2026-12-24. They are
// those of a request with the inference_geo "global", which each model here has to take. A model
// that is not here is not run, as nothing could bound what it costs.
var prices = map[string][]price{
	"claude-opus-5-6":   {{math.MaxInt, 4, 5, 0.20, 20}},
	"claude-sonnet-5-6": {{math.MaxInt, 2, 2.50, 0.10, 10}},
	"claude-haiku-5-5": {
		{100_000, 0.10, 0.125, 0.01, 0.50},
		{math.MaxInt, 0.50, 0.625, 0.05, 2.50},
	},
}

// models are the models that have a price.
func models() []string {
	return slices.Sorted(maps.Keys(prices))
}

// priceOf returns the price of a request of model with this many tokens of input, and false for a
// model that has no price.
func priceOf(model string, input int) (price, bool) {
	for _, p := range prices[model] {
		if input <= p.upTo {
			return p, true
		}
	}
	return price{}, false
}

// cost is what a request with this usage costs.
func (p price) cost(u Usage) float64 {
	return (float64(u.Input)*p.input + float64(u.CacheWrite)*p.cacheWrite +
		float64(u.CacheRead)*p.cacheRead + float64(u.Output)*p.output) / 1e6
}

// worst is the most that a request with at most input tokens of input can cost: all of it written
// to the cache or not cached, whichever costs more, and the longest answer.
func (p price) worst(input int) float64 {
	return (float64(input)*max(p.input, p.cacheWrite) + maxTokens*p.output) / 1e6
}
