package orderentry

import (
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/matching"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// docs/BOOK-INDEX.md §8.2: the publisher's queue between the matcher and the pump.

func queueBatch(n int) []matching.Event {
	evs := make([]matching.Event, n)
	for i := range evs {
		o := &types.Order{ID: int64(i + 1), UserID: "alice", ClientOrderID: "c", Quantity: 1}
		evs[i] = matching.Event{Kind: matching.EventAccepted, Order: o}
	}
	return evs
}

// TestPublisherQueueIsBoundedAndCountsEveryDrop: with no pump, the queue never holds
// more than twice maxDepth, every event is either still queued or counted dropped,
// and what survives is the newest.
func TestPublisherQueueIsBoundedAndCountsEveryDrop(t *testing.T) {
	const maxDepth = 64
	pub := NewPublisher(NewRegistry("INC1", 8), maxDepth)
	batch := queueBatch(3)
	total := 0
	for i := 0; i < 1000; i++ {
		for j := range batch {
			batch[j].Order.ID = int64(total + j + 1)
		}
		pub.OnEvents(batch)
		total += len(batch)
		if n := len(pub.pending); n > 2*maxDepth {
			t.Fatalf("after %d events the queue holds %d, over 2*maxDepth=%d", total, n, 2*maxDepth)
		}
	}
	if got := len(pub.pending) + int(pub.Dropped()); got != total {
		t.Errorf("queued %d + dropped %d = %d, want every one of %d events accounted for",
			len(pub.pending), pub.Dropped(), got, total)
	}
	if last := pub.pending[len(pub.pending)-1].order.ID; last != int64(total) {
		t.Errorf("the newest event queued is %d, want %d: the cut dropped the wrong end", last, total)
	}
	for i := 1; i < len(pub.pending); i++ {
		if pub.pending[i].order.ID != pub.pending[i-1].order.ID+1 {
			t.Fatalf("queue is not contiguous at %d: %d then %d", i, pub.pending[i-1].order.ID, pub.pending[i].order.ID)
		}
	}
}

// TestAStalledPumpShiftsTheQueueRarely: dropping used to shift the whole queue on
// every batch, so the matcher's cost per event grew with maxDepth. Each cut copies
// maxDepth events, so the queue must be cut at most once per maxDepth events. It
// counts cuts rather than timing them: a deeper queue is slower per event anyway once
// it outgrows the CPU cache, by an amount that depends on the machine.
func TestAStalledPumpShiftsTheQueueRarely(t *testing.T) {
	for _, maxDepth := range []int{64, 1024, 8192} {
		pub := NewPublisher(NewRegistry("INC1", 8), maxDepth)
		batch := queueBatch(4)
		events, cuts, dropped := 0, 0, uint64(0)
		for events < 10*maxDepth {
			pub.OnEvents(batch)
			events += len(batch)
			if d := pub.Dropped(); d != dropped {
				cuts, dropped = cuts+1, d
			}
		}
		if cuts == 0 || cuts > events/maxDepth {
			t.Errorf("depth %d: %d cuts over %d events, want 1 to %d", maxDepth, cuts, events, events/maxDepth)
		}
	}
}

// TestPublisherQueuesWithoutAllocating: once warm, OnEvents copies events into its
// reused buffer and allocates nothing, which is what it promises the matching
// goroutine.
func TestPublisherQueuesWithoutAllocating(t *testing.T) {
	pub := NewPublisher(NewRegistry("INC1", 8), 256)
	batch := queueBatch(3)
	batch[1].Trade = &types.Trade{ID: 9, Quantity: 1}
	for i := 0; i < 2000; i++ { // past the first cut, so the buffer is at its size
		pub.OnEvents(batch)
	}
	if a := testing.AllocsPerRun(1000, func() { pub.OnEvents(batch) }); a != 0 {
		t.Errorf("OnEvents: %v allocs per batch, want 0", a)
	}
}
