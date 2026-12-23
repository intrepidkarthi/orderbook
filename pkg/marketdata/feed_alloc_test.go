package marketdata

import (
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/matching"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// TestFeedPublishesWithoutAllocating holds docs/BOOK-INDEX.md §8: the feed runs on
// the matching goroutine, once per batch, and in steady state it must not allocate.
// It allocated three times a batch — a key slice, sort.Slice's reflective swapper,
// and a fresh delta buffer — which on the bench tape was 114,000 allocations a
// replay, fourteen times the engine's own.
func TestFeedPublishesWithoutAllocating(t *testing.T) {
	feed := NewFeed("inc", 1024)
	cfg := matching.DefaultConfig("X")
	cfg.EventSink = feed
	e := matching.NewEngine(cfg)
	buf := make([]types.Trade, 0, 8)

	// A resting book on both sides, so each step changes a level that exists.
	for i := int64(0); i < 20; i++ {
		buy, _ := types.NewOrder("mm", "X", types.SideBuy, types.OrderTypeLimit, 90-i, 10, types.TIFGoodTillCancel)
		sell, _ := types.NewOrder("mm", "X", types.SideSell, types.OrderTypeLimit, 110+i, 10, types.TIFGoodTillCancel)
		buf, _, _ = e.Match(buy, buf[:0])
		buf, _, _ = e.Match(sell, buf[:0])
	}
	const runs = 500
	orders := make([]*types.Order, runs+1)
	for i := range orders {
		orders[i], _ = types.NewOrder("q", "X", types.SideBuy, types.OrderTypeLimit, 95, 3, types.TIFGoodTillCancel)
	}
	i := 0
	step := func() { // a quote joins a level and leaves it: two batches, two deltas
		buf, _, _ = e.Match(orders[i], buf[:0])
		_, _ = e.Cancel(orders[i].ID, "q")
		i++
	}
	if a := testing.AllocsPerRun(runs, step); a != 0 {
		t.Errorf("a place-and-cancel through an engine publishing to a Feed: %v allocs/op, want 0", a)
	}
	if feed.Seq() == 0 {
		t.Fatal("the feed published nothing, so the measurement proves nothing")
	}
}
