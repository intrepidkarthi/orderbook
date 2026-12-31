package orderentry

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/intrepidkarthi/orderbook/pkg/matching"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// Publisher is the EventSink that carries engine events out to per-account
// streams without ever blocking the matching goroutine.
//
// The EventSink contract is strict for a reason: OnEvents runs ON the matching
// goroutine, so anything it waits for stops the venue. It therefore does exactly
// two things — copy the batch by value into a bounded queue, and return.
//
// The copy is not an optimisation, it is required. matching.Event holds pointers
// into engine-owned state that the matcher keeps mutating after OnEvents returns,
// so a publisher that retained the slice or its pointers would read whatever the
// engine happened to do next.
type Publisher struct {
	mu       sync.Mutex
	cond     *sync.Cond
	pending  []queuedEvent    // the matcher appends here
	spare    []queuedEvent    // the pump's last batch, emptied, for pending to swap in
	view     []matching.Event // the pump's pointer view of a batch; pump-owned
	closed   bool
	pumping  bool // Pump is running, so it owns finishing
	dropped  atomic.Uint64
	maxDepth int
	reg      *Registry
	done     chan struct{}
	busy     bool       // the pump is mid-batch
	drained  *sync.Cond // signalled when the queue empties
	doneOnce sync.Once  // whoever finishes first closes done
	// observe, if set, receives each batch's wait and fan-out time
	// (ObservePublish). since is when the queue last went from empty to not.
	observe func(wait, fanout time.Duration)
	since   time.Time
}

// ObservePublish sets fn to receive, for each batch the pump takes, how long its
// oldest event waited in the queue and how long fanning the batch out to the
// account streams took (docs/STAGES.md). Call it before Pump; nil, the default,
// reads no clock.
func (p *Publisher) ObservePublish(fn func(wait, fanout time.Duration)) {
	p.mu.Lock()
	p.observe = fn
	p.mu.Unlock()
}

// NewPublisher builds a publisher feeding reg. maxDepth bounds the queue between
// the matcher and the pump; when it is exceeded the OLDEST events are dropped
// and counted. The cut happens once the queue reaches twice maxDepth, back down to
// maxDepth, so the queue never holds more than 2*maxDepth events and dropping costs
// O(1) per event (docs/BOOK-INDEX.md §8.2).
//
// Dropping is the deliberate choice. The alternatives are worse: blocking stops
// the matching goroutine, which converts one slow consumer into a venue-wide
// outage, and growing without limit converts it into an out-of-memory kill. A
// dropped batch is visible through Dropped, and a client that missed messages
// discovers it through the sequence gap rather than being told it is up to date.
func NewPublisher(reg *Registry, maxDepth int) *Publisher {
	if maxDepth <= 0 {
		maxDepth = 1 << 14
	}
	p := &Publisher{maxDepth: maxDepth, reg: reg, done: make(chan struct{})}
	p.cond = sync.NewCond(&p.mu)
	p.drained = sync.NewCond(&p.mu)
	return p
}

// queuedEvent is one event held by value until the pump publishes it. The order and
// trade an event points at are engine-owned and mutate the moment OnEvents returns,
// so they are copied; they are copied INTO this slot rather than onto the heap,
// because the registry keeps none of the pointers past Publish (it copies the fields
// it needs), so the copy only has to outlive one pump batch. Two heap copies per
// event were the publisher's cost on the matching goroutine (docs/BOOK-INDEX.md §8.2).
type queuedEvent struct {
	ev       matching.Event // with Order and Trade nil; the pump points them at the copies
	order    types.Order
	trade    types.Trade
	hasOrder bool
	hasTrade bool
}

// OnEvents implements matching.EventSink. It runs on the matching goroutine and
// must stay allocation-light and wait-free.
func (p *Publisher) OnEvents(evs []matching.Event) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if p.observe != nil && len(p.pending) == 0 && len(evs) > 0 {
		p.since = time.Now()
	}
	for i := range evs {
		e := &evs[i]
		p.pending = append(p.pending, queuedEvent{ev: *e})
		q := &p.pending[len(p.pending)-1]
		q.ev.Order, q.ev.Trade = nil, nil
		if e.Order != nil {
			q.order, q.hasOrder = *e.Order, true
		}
		if e.Trade != nil {
			q.trade, q.hasTrade = *e.Trade, true
		}
	}
	// The oldest events past maxDepth are dropped, but not one batch at a time:
	// shifting the whole queue down on every batch once it was full cost the matching
	// goroutine maxDepth copies per command exactly when the pump was already behind,
	// which made a stalled pump slow the venue 146-fold (docs/BOOK-INDEX.md §8.2). The
	// queue now runs to twice maxDepth and is then cut back to maxDepth in one shift,
	// so a drop costs O(1) per event; an event the pump catches up to before the cut is
	// delivered rather than dropped.
	if len(p.pending) > 2*p.maxDepth {
		drop := len(p.pending) - p.maxDepth
		n := copy(p.pending, p.pending[drop:])
		clear(p.pending[n:])
		p.pending = p.pending[:n]
		p.dropped.Add(uint64(drop))
	}
	p.mu.Unlock()
	p.cond.Signal()
}

// Dropped reports how many events were discarded because the pump fell behind.
// Export it: a non-zero value means clients have gaps.
func (p *Publisher) Dropped() uint64 { return p.dropped.Load() }

// Pump runs the fan-out loop. Run it in its own goroutine; it returns when Close
// is called and the queue has drained.
//
// All encoding and fan-out happens here rather than in OnEvents, which is the
// whole point of the split: the matcher's cost is one value-copy per event, and
// everything expensive is somebody else's goroutine.
func (p *Publisher) Pump() {
	p.mu.Lock()
	if p.closed {
		// Closed before the pump ever ran: Close has already finished us, and
		// touching done here would close it twice.
		p.mu.Unlock()
		return
	}
	p.pumping = true
	p.mu.Unlock()

	defer p.finish()
	for {
		p.mu.Lock()
		for len(p.pending) == 0 && !p.closed {
			p.cond.Wait()
		}
		if len(p.pending) == 0 && p.closed {
			p.mu.Unlock()
			return
		}
		batch := p.pending
		p.pending, p.spare = p.spare, nil
		p.busy = true
		observe, since := p.observe, p.since
		p.mu.Unlock()

		var taken time.Time
		if observe != nil {
			taken = time.Now()
		}
		p.view = p.view[:0]
		for i := range batch {
			q := &batch[i]
			ev := q.ev
			if q.hasOrder {
				ev.Order = &q.order
			}
			if q.hasTrade {
				ev.Trade = &q.trade
			}
			p.view = append(p.view, ev)
		}
		p.reg.Publish(p.view)
		if observe != nil {
			observe(taken.Sub(since), time.Since(taken))
		}
		// Hand the batch back for the matcher to fill next. Cleared first, so neither
		// buffer keeps an account's strings or a reason alive past its batch.
		clear(p.view)
		clear(batch)

		p.mu.Lock()
		if p.spare == nil {
			p.spare = batch[:0]
		}
		p.busy = false
		if len(p.pending) == 0 {
			p.drained.Broadcast()
		}
		p.mu.Unlock()
	}
}

// finish marks the publisher finished exactly once, whether that is the pump
// exiting or Close deciding no pump will ever run.
func (p *Publisher) finish() { p.doneOnce.Do(func() { close(p.done) }) }

// Close stops the pump after it has drained, and waits for it.
//
// It does not require that Pump was ever started. A publisher constructed and
// then closed without pumping — an aborted startup, or a server built but never
// served — used to block here forever waiting on a goroutine that did not exist.
func (p *Publisher) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.done
		return
	}
	p.closed = true
	pumping := p.pumping
	p.mu.Unlock()

	p.cond.Broadcast()
	if !pumping {
		p.finish()
		return
	}
	<-p.done
}

// Wait blocks until every event queued so far has been fanned out. It exists for
// tests and orderly shutdown; a server never calls it on the hot path.
func (p *Publisher) Wait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.pending) > 0 || p.busy {
		p.cond.Signal()
		p.drained.Wait()
	}
}
