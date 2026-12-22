package matching

import (
	"sort"
	"testing"
	"time"

	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// Pinning tests for docs/COMMAND-TIME.md, the ones that need only an Engine. The
// replay defects need a log and live in pkg/wal/command_time_test.go.

// TestRestoredOrdersStillExpire is COMMAND-TIME defect 2: the deadline heap was not
// in the snapshot, so a GTD or DAY order restored from one rested forever.
func TestRestoredOrdersStillExpire(t *testing.T) {
	start := time.Date(2026, 7, 31, 9, 0, 0, 0, time.UTC)
	close := start.Add(8 * time.Hour)
	clk := &fakeClock{t: start}
	e := expiryEngine(t, clk, close)

	gtd := datedOrder(t, "mm", types.TIFGoodTillDate, 100, 10, start.Add(30*time.Minute))
	day := datedOrder(t, "mm", types.TIFDay, 99, 10, time.Time{})
	for _, o := range []*types.Order{gtd, day} {
		if res := e.Process(o); res.RejectionReason != nil {
			t.Fatalf("%s rejected: %v", o.TimeInForce, res.RejectionReason)
		}
	}

	cfg := DefaultConfig("X")
	cfg.Clock = clk.now
	cfg.SessionClose = func() time.Time { return close }
	r, err := RestoreEngine(cfg, e.TakeSnapshot())
	if err != nil {
		t.Fatalf("RestoreEngine: %v", err)
	}
	if got, want := r.PendingExpiries(), 2; got != want {
		t.Errorf("restored engine schedules %d deadlines, want %d", got, want)
	}

	clk.add(time.Hour) // past the GTD deadline, before the close
	r.ExpireDue()
	if _, ok := r.Book().Get(gtd.ID); ok {
		t.Error("the GTD order is still resting an hour past its deadline")
	}
	if _, ok := r.Book().Get(day.ID); !ok {
		t.Error("the DAY order left before the close")
	}

	clk.add(8 * time.Hour) // past the close
	r.ExpireDue()
	if n := r.OrderCount(); n != 0 {
		t.Errorf("book holds %d orders after every deadline passed", n)
	}
}

// TestCancelAllOrdersTrailingStopsById is COMMAND-TIME defect 4: CancelAllForUser
// ranged over the trailing-stop map, so the order it cancelled them in, and the order
// of the events it emitted, changed from run to run.
func TestCancelAllOrdersTrailingStopsById(t *testing.T) {
	e := newEngine()
	seedWithLastPrice(t, e)
	const n = 32
	for i := 0; i < n; i++ {
		if res := e.ProcessTrailingStop(trailingStop(t, "mm", types.SideSell, 1, 5)); res.Status != types.OrderStatusPendingTrigger {
			t.Fatalf("trailing stop %d: status %q, want PENDING_TRIGGER", i, res.Status)
		}
	}
	out := e.CancelAllForUser("mm")
	var ids []int64
	for _, o := range out {
		if o.Type == types.OrderTypeMarket { // the trailing stops' orders; the seed's are limits
			ids = append(ids, o.ID)
		}
	}
	if len(ids) != n {
		t.Fatalf("cancelled %d trailing stops, want %d", len(ids), n)
	}
	if !sort.SliceIsSorted(ids, func(i, j int) bool { return ids[i] < ids[j] }) {
		t.Errorf("trailing stops cancelled out of id order: %v", ids)
	}
}
