package matching

import (
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// idxOfKind returns the index of the first event of kind k for orderID, or -1.
func idxOfKind(evs []recEvent, k EventKind, orderID int64) int {
	for i, e := range evs {
		if e.kind == k && e.orderID == orderID {
			return i
		}
	}
	return -1
}

// TestEventStream_TriggeredOnArrival covers a stop whose trigger price the market
// has already reached: it fires as it arrives, and a consumer must see TRIGGERED
// for it rather than having to infer a firing from the order simply appearing.
func TestEventStream_TriggeredOnArrival(t *testing.T) {
	sink := &recSink{}
	cfg := DefaultConfig("X")
	cfg.EventSink = sink
	e := NewEngine(cfg)
	seedWithLastPrice(t, e) // last = 100

	stop, err := types.NewStopOrder(marketOrder(t, "stopper", types.SideSell, 2), 100)
	if err != nil {
		t.Fatalf("NewStopOrder: %v", err)
	}
	e.ProcessStop(stop)

	if idxOfKind(sink.got, EventTriggered, stop.Order.ID) < 0 {
		t.Fatalf("no TRIGGERED for order %d: %+v", stop.Order.ID, sink.got)
	}
}

// TestEventStream_TriggeredForACascadeFiredStop covers a resting stop fired by a
// print from another order's walk. TRIGGERED must come before the ACCEPTED that
// announces the stop as a live order: that ordering is what tells a consumer this
// order was triggered rather than submitted.
func TestEventStream_TriggeredForACascadeFiredStop(t *testing.T) {
	sink := &recSink{}
	cfg := DefaultConfig("X")
	cfg.EventSink = sink
	e := NewEngine(cfg)

	e.Process(lim(t, "maker", types.SideSell, 100, 10))
	stop, err := types.NewStopOrder(lim(t, "stopper", types.SideSell, 90, 1), 100)
	if err != nil {
		t.Fatalf("NewStopOrder: %v", err)
	}
	e.ProcessStop(stop) // rests off-book

	e.Process(lim(t, "taker", types.SideBuy, 100, 4)) // prints at 100 and fires the stop

	trig := idxOfKind(sink.got, EventTriggered, stop.Order.ID)
	if trig < 0 {
		t.Fatalf("no TRIGGERED for order %d: %+v", stop.Order.ID, sink.got)
	}
	// The stop's own resting ACCEPTED is published when it is accepted for
	// trigger; the announcement that matters here is the one after the firing,
	// which says the stop is now a live order.
	live := -1
	for i := trig + 1; i < len(sink.got); i++ {
		if sink.got[i].kind == EventAccepted && sink.got[i].orderID == stop.Order.ID {
			live = i
			break
		}
	}
	if live < 0 {
		t.Errorf("TRIGGERED at %d was not followed by an ACCEPTED for order %d: %+v", trig, stop.Order.ID, sink.got)
	}
}

// TestEventStream_TriggeredForATrailingStop covers the trailing-stop path, which
// reaches emitTriggered through checkTrailingStops rather than cascadeStops.
func TestEventStream_TriggeredForATrailingStop(t *testing.T) {
	sink := &recSink{}
	cfg := DefaultConfig("X")
	cfg.EventSink = sink
	e := NewEngine(cfg)
	seedWithLastPrice(t, e) // last = 100

	ts := trailingStop(t, "trader", types.SideSell, 3, 5) // stop starts at 95
	if res := e.ProcessTrailingStop(ts); res.Status != types.OrderStatusPendingTrigger {
		t.Fatalf("setup: status = %q, want PENDING_TRIGGER", res.Status)
	}

	e.Process(marketOrder(t, "seller", types.SideSell, 11)) // drives the price to the trail

	if idxOfKind(sink.got, EventTriggered, ts.Order.ID) < 0 {
		t.Fatalf("no TRIGGERED for trailing stop %d: %+v", ts.Order.ID, sink.got)
	}
}

// TestEventStream_TriggeredForAnOCOStopLeg covers the third way a stop reaches the
// cascade: an OCO bracket whose stop-loss leg fires after the primary rested.
func TestEventStream_TriggeredForAnOCOStopLeg(t *testing.T) {
	sink := &recSink{}
	cfg := DefaultConfig("X")
	cfg.EventSink = sink
	e := NewEngine(cfg)
	seedWithLastPrice(t, e) // last = 100, bids 100/96/95

	oco := makeOCO(t) // take-profit 105, stop-loss 95
	e.ProcessOCO(oco)

	e.Process(marketOrder(t, "seller", types.SideSell, 11)) // drives the price to 95

	if idxOfKind(sink.got, EventTriggered, oco.Stop.Order.ID) < 0 {
		t.Fatalf("no TRIGGERED for OCO stop leg %d: %+v", oco.Stop.Order.ID, sink.got)
	}
}
