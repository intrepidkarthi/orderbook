package orderbook

import (
	"errors"
	"math"
	"runtime"
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/types"
)

func limit(t *testing.T, user string, side types.Side, price, qty int64) *types.Order {
	t.Helper()
	o, err := types.NewOrder(user, "BTC-USD", side, types.OrderTypeLimit, price, qty, types.TIFGoodTillCancel)
	if err != nil {
		t.Fatalf("NewOrder: %v", err)
	}
	return o
}

func mustAdd(t *testing.T, ob *OrderBook, o *types.Order) {
	t.Helper()
	if err := ob.Add(o); err != nil {
		t.Fatalf("Add: %v", err)
	}
}

func TestEmptyBook(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	if _, _, ok := ob.BestBid(); ok {
		t.Error("empty book should have no best bid")
	}
	if _, _, ok := ob.BestAsk(); ok {
		t.Error("empty book should have no best ask")
	}
	if _, ok := ob.Spread(); ok {
		t.Error("empty book should have no spread")
	}
	if _, ok := ob.MidPrice(); ok {
		t.Error("empty book should have no mid")
	}
	if ob.Count() != 0 {
		t.Error("empty book count should be 0")
	}
}

func TestBestBidAsk_SpreadMid(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	mustAdd(t, ob, limit(t, "a", types.SideBuy, 99, 1))
	mustAdd(t, ob, limit(t, "b", types.SideBuy, 100, 2)) // better bid
	mustAdd(t, ob, limit(t, "c", types.SideSell, 102, 1))
	mustAdd(t, ob, limit(t, "d", types.SideSell, 101, 3)) // better ask

	bid, bidQty, ok := ob.BestBid()
	if !ok || bid != 100 || bidQty != 2 {
		t.Errorf("best bid = %d (qty %d), want 100 (qty 2)", bid, bidQty)
	}
	ask, askQty, ok := ob.BestAsk()
	if !ok || ask != 101 || askQty != 3 {
		t.Errorf("best ask = %d (qty %d), want 101 (qty 3)", ask, askQty)
	}
	if sp, _ := ob.Spread(); sp != 1 {
		t.Errorf("spread = %d, want 1", sp)
	}
	// Mid is floored integer ticks: (100+101)/2 = 100.
	if mid, _ := ob.MidPrice(); mid != 100 {
		t.Errorf("mid = %d, want 100 (floored)", mid)
	}
}

func TestPriceOrdering(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	// Insert deliberately out of order.
	for _, p := range []int64{100, 103, 101, 104, 102} {
		mustAdd(t, ob, limit(t, "u", types.SideBuy, p, 1))
	}
	for _, p := range []int64{110, 107, 109, 106, 108} {
		mustAdd(t, ob, limit(t, "u", types.SideSell, p, 1))
	}

	// Bids descending (best first).
	wantBids := []int64{104, 103, 102, 101, 100}
	for i, l := range ob.GetBidLevels(10) {
		if l.Price != wantBids[i] {
			t.Errorf("bid level %d = %d, want %d", i, l.Price, wantBids[i])
		}
	}
	// Asks ascending (best first).
	wantAsks := []int64{106, 107, 108, 109, 110}
	for i, l := range ob.GetAskLevels(10) {
		if l.Price != wantAsks[i] {
			t.Errorf("ask level %d = %d, want %d", i, l.Price, wantAsks[i])
		}
	}
}

func TestFIFOWithinLevel(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	first := limit(t, "a", types.SideBuy, 100, 1)
	second := limit(t, "b", types.SideBuy, 100, 2)
	third := limit(t, "c", types.SideBuy, 100, 3)
	mustAdd(t, ob, first)
	mustAdd(t, ob, second)
	mustAdd(t, ob, third)

	orders := ob.GetOrdersAtPrice(types.SideBuy, 100)
	if len(orders) != 3 {
		t.Fatalf("got %d orders, want 3", len(orders))
	}
	if orders[0].ID != first.ID || orders[1].ID != second.ID || orders[2].ID != third.ID {
		t.Error("orders not in FIFO (insertion) order")
	}
	// Aggregate quantity at the level.
	if _, qty, _ := ob.BestBid(); qty != 6 {
		t.Errorf("level qty = %d, want 6", qty)
	}
	// Peek returns the oldest.
	if ob.PeekBestBidOrder().ID != first.ID {
		t.Error("peek should return oldest order at best bid")
	}
}

func TestRemove_CleansLevel(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	best := limit(t, "a", types.SideSell, 101, 1)
	next := limit(t, "b", types.SideSell, 102, 1)
	mustAdd(t, ob, best)
	mustAdd(t, ob, next)

	if _, err := ob.Remove(best.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	// Best ask should now be the next level.
	if ask, _, ok := ob.BestAsk(); !ok || ask != 102 {
		t.Errorf("best ask after remove = %d, want 102", ask)
	}
	if ob.Count() != 1 {
		t.Errorf("count = %d, want 1", ob.Count())
	}
	// Removing again is not found.
	if _, err := ob.Remove(best.ID); !errors.Is(err, types.ErrOrderNotFound) {
		t.Errorf("remove missing err = %v, want ErrOrderNotFound", err)
	}
}

func TestUpdateOrderQuantity(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	o := limit(t, "a", types.SideBuy, 100, 10)
	mustAdd(t, ob, o)
	ob.UpdateOrderQuantity(o.ID, 4)
	if _, qty, _ := ob.BestBid(); qty != 6 {
		t.Errorf("level qty after partial = %d, want 6", qty)
	}
}

func TestRestoreOrderQuantity(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	o := limit(t, "a", types.SideSell, 101, 10)
	mustAdd(t, ob, o)

	// Simulate a partial fill in place, then undo it.
	ob.UpdateOrderQuantity(o.ID, 4)
	if _, qty, _ := ob.BestAsk(); qty != 6 {
		t.Fatalf("after partial: level qty = %d, want 6", qty)
	}
	ob.RestoreOrderQuantity(o.ID, 4)
	if _, qty, _ := ob.BestAsk(); qty != 10 {
		t.Errorf("after restore: level qty = %d, want 10", qty)
	}
	// Restoring an unknown id is a no-op (no panic).
	ob.RestoreOrderQuantity(999999, 1)
}

func TestDuplicateAddIgnored(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD", MaxOrders: 1})
	o := limit(t, "a", types.SideBuy, 100, 1)
	mustAdd(t, ob, o)
	sequenceNum := ob.Snapshot(1).SequenceNum
	mustAdd(t, ob, o) // ignored, no error
	if ob.Count() != 1 {
		t.Errorf("count = %d, want 1 (duplicate ignored)", ob.Count())
	}
	if got := ob.Snapshot(1).SequenceNum; got != sequenceNum {
		t.Errorf("sequence = %d, want %d (duplicate ignored)", got, sequenceNum)
	}
}

func TestOrderBookFull(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD", MaxOrders: 2})
	mustAdd(t, ob, limit(t, "a", types.SideBuy, 100, 1))
	mustAdd(t, ob, limit(t, "b", types.SideBuy, 99, 1))
	err := ob.Add(limit(t, "c", types.SideBuy, 98, 1))
	if !errors.Is(err, types.ErrOrderBookFull) {
		t.Errorf("err = %v, want ErrOrderBookFull", err)
	}
}

func TestSnapshot(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	mustAdd(t, ob, limit(t, "a", types.SideBuy, 100, 2))
	mustAdd(t, ob, limit(t, "b", types.SideBuy, 99, 1))
	mustAdd(t, ob, limit(t, "c", types.SideSell, 101, 3))
	ob.SetLastTradePrice(100)

	snap := ob.Snapshot(5)
	if snap.Symbol != "BTC-USD" {
		t.Errorf("symbol = %q", snap.Symbol)
	}
	if len(snap.Bids) != 2 || len(snap.Asks) != 1 {
		t.Fatalf("bids=%d asks=%d, want 2/1", len(snap.Bids), len(snap.Asks))
	}
	if snap.Bids[0].Price != 100 || snap.Bids[0].Quantity != 2 {
		t.Errorf("top bid = %d x %d, want 100 x 2", snap.Bids[0].Price, snap.Bids[0].Quantity)
	}
	if snap.LastTradePrice != 100 {
		t.Errorf("last trade = %d, want 100", snap.LastTradePrice)
	}
}

// TestLadderInvariant checks the sorted-ladder invariant holds after many
// out-of-order insertions (exercises binary-search insertion).
func TestLadderInvariant(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	// Pseudo-random-ish but deterministic price sequence.
	prices := []int64{50, 12, 87, 33, 91, 5, 66, 42, 78, 21, 99, 3, 55, 60, 71}
	for _, p := range prices {
		mustAdd(t, ob, limit(t, "u", types.SideBuy, p, 1))
		mustAdd(t, ob, limit(t, "u", types.SideSell, p+1000, 1))
	}
	bids := ob.GetBidLevels(100)
	for i := 1; i < len(bids); i++ {
		if bids[i-1].Price <= bids[i].Price {
			t.Fatalf("bids not strictly descending at %d: %d !> %d", i, bids[i-1].Price, bids[i].Price)
		}
	}
	asks := ob.GetAskLevels(100)
	for i := 1; i < len(asks); i++ {
		if asks[i-1].Price >= asks[i].Price {
			t.Fatalf("asks not strictly ascending at %d: %d !< %d", i, asks[i-1].Price, asks[i].Price)
		}
	}
}

// TestLevelsAskedForMoreThanExist: "all levels" is a natural thing to ask for with a
// huge depth, and the reservation must follow the levels present, not the argument.
// Sized by the argument, math.MaxInt panicked and math.MaxInt32 reserved 16 GB.
func TestLevelsAskedForMoreThanExist(t *testing.T) {
	ob := New(Config{Symbol: "BTC-USD"})
	mustAdd(t, ob, limit(t, "a", types.SideBuy, 100, 1))
	mustAdd(t, ob, limit(t, "a", types.SideSell, 101, 1))
	for _, depth := range []int{math.MaxInt, math.MaxInt32, -1} {
		bids, asks := ob.GetBidLevels(depth), ob.GetAskLevels(depth)
		want := 1
		if depth < 0 {
			want = 0
		}
		if len(bids) != want || len(asks) != want || cap(bids) > 1 || cap(asks) > 1 {
			t.Fatalf("depth %d: %d bids (cap %d), %d asks (cap %d)", depth, len(bids), cap(bids), len(asks), cap(asks))
		}
	}
}

// TestIndexHintSizesTheIndexNotTheCap: a small hint starts small and still holds
// as many orders as MaxOrders allows, and a zero hint keeps the old sizing.
func TestIndexHintSizesTheIndexNotTheCap(t *testing.T) {
	small := New(Config{Symbol: "BTC-USD", MaxOrders: 1 << 20, IndexHint: 8})
	if n := len(small.nodes.buckets); n > 16 {
		t.Fatalf("IndexHint 8 started the index at %d buckets", n)
	}
	for i := 0; i < 5000; i++ {
		mustAdd(t, small, limit(t, "a", types.SideBuy, 100+int64(i%50), 1))
	}
	if small.Count() != 5000 {
		t.Fatalf("%d orders resting, want 5000", small.Count())
	}
	if def := New(Config{Symbol: "BTC-USD", MaxOrders: 1 << 12}); len(def.nodes.buckets) < 1<<12 {
		t.Fatalf("IndexHint 0 sized the index at %d buckets, under MaxOrders", len(def.nodes.buckets))
	}
}

// TestPreallocRestsWithoutAllocating: with Prealloc n, adding n orders and removing
// them again allocates nothing per order in the book; the default allocates at least
// one per order, so the option is what made the difference. Orders are built
// outside the measurement.
func TestPreallocRestsWithoutAllocating(t *testing.T) {
	const n = 2000
	measure := func(prealloc int) float64 {
		orders := make([]*types.Order, n)
		for i := range orders {
			side := types.SideBuy
			price := int64(1000 - i%50)
			if i%2 == 1 {
				side, price = types.SideSell, int64(1100+i%50)
			}
			orders[i] = limit(t, "u", side, price, 1)
			orders[i].ID = int64(i + 1)
		}
		ob := New(Config{Symbol: "BTC-USD", MaxOrders: 1 << 20, IndexHint: 8, Prealloc: prealloc})
		// One cold pass, counted directly: testing.AllocsPerRun warms up first,
		// and the warm-up fills the pools this test is about.
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		for _, o := range orders {
			if err := ob.Add(o); err != nil {
				t.Fatal(err)
			}
		}
		for _, o := range orders {
			if _, err := ob.Remove(o.ID); err != nil {
				t.Fatal(err)
			}
		}
		runtime.ReadMemStats(&after)
		return float64(after.Mallocs - before.Mallocs)
	}
	// A small constant is allowed, never one per order: the first account is
	// interned once, and MemStats counts the runtime's own allocations too.
	if got := measure(n); got > 8 {
		t.Fatalf("Prealloc %d: %v allocations resting and removing %d orders", n, got, n)
	}
	if got := measure(0); got < n {
		t.Fatalf("without Prealloc: %v allocations for %d orders; the test no longer shows what the option removes", got, n)
	}
}

// TestAddRefusesDuplicateIDs pins BOOK-LADDER §5.2: whichever way an id arrives, a
// second order with it is not rested. A caller-supplied duplicate is caught by the
// first lookup; an id the book assigns can still collide with one a caller supplied
// earlier, and is caught by the second.
func TestAddRefusesDuplicateIDs(t *testing.T) {
	ob := New(Config{Symbol: "X"})

	first := limit(t, "a", types.SideBuy, 100, 1)
	first.ID = 7
	if err := ob.Add(first); err != nil {
		t.Fatal(err)
	}
	dup := limit(t, "b", types.SideBuy, 101, 1)
	dup.ID = 7
	if err := ob.Add(dup); err != nil {
		t.Fatal(err)
	}
	if got, _ := ob.Get(7); got != first || ob.Count() != 1 {
		t.Fatalf("supplied duplicate id rested: count %d, Get(7) is first: %v", ob.Count(), got == first)
	}

	// The book numbers from 1, so a caller-supplied id 1 is where its own counter
	// lands next.
	one := limit(t, "c", types.SideBuy, 99, 1)
	one.ID = 1
	if err := ob.Add(one); err != nil {
		t.Fatal(err)
	}
	assigned := limit(t, "d", types.SideBuy, 98, 1)
	if err := ob.Add(assigned); err != nil {
		t.Fatal(err)
	}
	if got, _ := ob.Get(1); got != one || ob.Count() != 2 {
		t.Fatalf("assigned id collided and rested: count %d, Get(1) is the supplied order: %v", ob.Count(), got == one)
	}
}

// TestLastTradePriceIsSafeAcrossGoroutines is docs/LAST-TRADE.md §6: the last trade
// price is set without the book's mutex, so a writer setting it while readers take it
// and take snapshots must be clean under -race, and readers must only ever see a
// value that was set.
func TestLastTradePriceIsSafeAcrossGoroutines(t *testing.T) {
	ob := New(Config{Symbol: "X"})
	mustAdd(t, ob, limit(t, "a", types.SideBuy, 100, 1))
	const n = 20_000
	done := make(chan struct{})
	errs := make(chan string, 2)
	for range 2 {
		go func() {
			for {
				select {
				case <-done:
					errs <- ""
					return
				default:
				}
				if p := ob.LastTradePrice(); p < 0 || p > n {
					errs <- "read a price that was never set"
					return
				}
				if s := ob.Snapshot(1); s.LastTradePrice < 0 || s.LastTradePrice > n {
					errs <- "snapshot carried a price that was never set"
					return
				}
			}
		}()
	}
	for i := int64(1); i <= n; i++ {
		ob.SetLastTradePrice(i)
	}
	close(done)
	for range 2 {
		if e := <-errs; e != "" {
			t.Fatal(e)
		}
	}
	if got := ob.LastTradePrice(); got != n {
		t.Fatalf("last trade price %d after the writer finished, want %d", got, n)
	}
}

// TestRestorePutsAnOrderBackInItsPlace: whatever order removed orders come back in, each
// lands where its rank says, and the level's totals follow.
func TestRestorePutsAnOrderBackInItsPlace(t *testing.T) {
	for _, back := range [][]int{{0, 1, 3}, {3, 1, 0}, {1, 3, 0}} {
		ob := New(Config{Symbol: "BTC-USD"})
		orders := make([]*types.Order, 5)
		ranks := make([]uint64, 5)
		for i := range orders {
			orders[i] = limit(t, "u", types.SideSell, 100, int64(i+1))
			mustAdd(t, ob, orders[i])
			ranks[i], _ = ob.Rank(orders[i].ID)
		}
		for _, i := range []int{0, 1, 3} {
			if _, err := ob.Remove(orders[i].ID); err != nil {
				t.Fatal(err)
			}
		}
		for _, i := range back {
			ob.Restore(orders[i], ranks[i])
			ob.Restore(orders[i], ranks[i]) // already resting: ignored
		}
		got := ob.GetOrdersAtPrice(types.SideSell, 100)
		if len(got) != 5 || ob.Count() != 5 || ob.OrdersByUser("u") != 5 {
			t.Fatalf("restored in order %v: %d orders at the level, %d in the book", back, len(got), ob.Count())
		}
		for i, o := range got {
			if o != orders[i] {
				t.Errorf("restored in order %v: place %d holds order %d, want %d", back, i, o.ID, orders[i].ID)
			}
		}
		if _, qty, _ := ob.BestAsk(); qty != 15 {
			t.Errorf("restored in order %v: the level publishes %d, want 15", back, qty)
		}
	}

	// A level that emptied meanwhile is recreated, and a later arrival stays behind.
	ob := New(Config{Symbol: "BTC-USD"})
	first := limit(t, "u", types.SideBuy, 100, 1)
	mustAdd(t, ob, first)
	rank, _ := ob.Rank(first.ID)
	if _, err := ob.Remove(first.ID); err != nil {
		t.Fatal(err)
	}
	second := limit(t, "v", types.SideBuy, 100, 1)
	mustAdd(t, ob, second)
	ob.Restore(first, rank)
	if got, _ := ob.FrontOrder(types.SideBuy); got != first {
		t.Errorf("order %d is at the front, want the restored order %d", got.ID, first.ID)
	}
	if _, ok := ob.Rank(999); ok {
		t.Error("Rank answered for an order that is not resting")
	}
}
