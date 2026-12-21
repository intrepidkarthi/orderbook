package matching

import (
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// gateRuns is how many steady-state operations each zero-alloc case measures. It is
// fixed rather than left to testing.Benchmark, whose b.N grows until a second has
// passed: the benchmarks build their orders up front, two per step, so on a fast
// machine the gate held 2.6 GB to answer a question that 10,000 steps answer.
const gateRuns = 10000

// TestZeroAllocHotPath is a regression gate: the steady-state submit/cancel/match
// hot path must allocate nothing on the heap. A GC pause from a stray allocation
// is exactly what stalls a single-writer engine, so this is enforced in CI, not
// left to the benchmark. It runs the bodies of BenchmarkEngine_MatchInto and
// BenchmarkEngine_CancelReplaceInto for a fixed number of steps and asserts 0
// allocs per step — the property that distinguishes this engine from
// decimal-based or slice-returning matchers.
func TestZeroAllocHotPath(t *testing.T) {
	cases := []struct {
		name string
		step func(n int) func()
	}{
		{"Match (maker+taker+trade)", matchIntoSteps},
		{"CancelReplace (MM churn)", cancelReplaceIntoSteps},
	}
	for _, c := range cases {
		// AllocsPerRun calls the step once more than runs, to warm up.
		if a := testing.AllocsPerRun(gateRuns, c.step(gateRuns+1)); a != 0 {
			t.Errorf("%s: %v allocs/op, want 0", c.name, a)
		}
	}
}

// matchIntoSteps is BenchmarkEngine_MatchInto's setup for n steps, returning its
// loop body.
func matchIntoSteps(n int) func() {
	makers := make([]*types.Order, n)
	takers := make([]*types.Order, n)
	for i := range makers {
		makers[i] = mkOrder("maker", types.SideSell, 1000, 1)
		takers[i] = mkOrder("taker", types.SideBuy, 1000, 1)
	}
	e := NewEngine(DefaultConfig("X"))
	buf := make([]types.Trade, 0, 8)
	i := 0
	return func() {
		buf, _, _ = e.Match(makers[i], buf[:0])
		buf, _, _ = e.Match(takers[i], buf[:0])
		i++
	}
}

// cancelReplaceIntoSteps is BenchmarkEngine_CancelReplaceInto's setup for n steps,
// returning its loop body.
func cancelReplaceIntoSteps(n int) func() {
	const K = 5000
	e := NewEngine(Config{Symbol: "X", MaxOrders: K + 10})
	buf := make([]types.Trade, 0, 8)
	live := make([]*types.Order, K)
	for i := range live {
		live[i] = mkOrder("mm", types.SideBuy, int64(1000+i%2000), 1)
		buf, _, _ = e.Match(live[i], buf[:0])
	}
	repl := make([]*types.Order, n)
	for i := range repl {
		repl[i] = mkOrder("mm", types.SideBuy, int64(1000+i%2000), 1)
	}
	i := 0
	return func() {
		j := i % K
		_, _ = e.Cancel(live[j].ID, "mm")
		buf, _, _ = e.Match(repl[i], buf[:0])
		live[j] = repl[i]
		i++
	}
}
