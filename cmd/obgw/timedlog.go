package main

import (
	"time"

	"github.com/intrepidkarthi/orderbook/pkg/matching"
	"github.com/intrepidkarthi/orderbook/pkg/observability"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// timedLog is a CommandLog that times every append into a histogram.
//
// # Why the timing is here and not in pkg/wal
//
// A library that reaches for a metrics collector has chosen its embedder's
// monitoring stack. pkg/wal is embeddable without pkg/observability today and stays
// that way; the alternative is a Writer taking a metrics interface, which is a
// dependency in a frozen exported surface for a facility one embedder uses.
//
// It also keeps the measurement out of a critical section that is hard to reason
// about. Writer.append runs entirely under w.mu, and that lock is load-bearing for
// rotation correctness; a timing hook inside it is a place a future change can
// deadlock. Timing the call from out here measures the same interval and cannot.
//
// Somebody embedding pkg/wal will find it exports no latency and may read that as a
// gap. It was declined, and this file is the seam they want: wrap the CommandLog,
// time the call, feed whatever collector they already run.
//
// # The rule that decides where this sits
//
// The append histogram never contains an fsync, and the sync histogram contains
// nothing but one.
//
// So under -sync-every-command the composition is syncingLog{timedLog{Writer}} and
// never the other way round. Outside, this would measure syncingLog's fsync as part
// of the append, and the append histogram in the mode where durability matters most
// would be a copy of the sync histogram under a different name.
//
// Read wrong, that looks broken under -sync-every-command: the append histogram
// reads ~1.6 µs while the venue moves at milliseconds per command. That is the
// metric refusing to average two costs with different causes and different fixes.
// The append is the venue's own work; the sync is the storage device; a per-command
// venue's true cost is the sum, which the exposition gives one term at a time.
//
// # What it costs
//
// Two time.Now() reads and one Observe, about 80 ns, on the matching goroutine —
// roughly 5% of a 1,625 ns append and 0.4% of the 18,260 ns group-committed write
// path. Zero allocations: time.Time and time.Duration are values, nothing is boxed,
// and the bucket search is a sort.Search over seventeen constants followed by three
// atomic adds.
//
// Sampling was rejected. One-in-N would cut that cost and would lose the one event
// this histogram exists to catch: a rotation costs 12.4 ms inside a single append,
// once every four minutes at the shipped segment size, and a 1-in-1,000 sample sees
// it approximately never. The tail is the whole reason to measure the append.
//
// # It must be exhaustive
//
// Sixteen methods. A decorator that forgets one silently stops timing an entire
// command kind — AppendSetPhase being the obvious candidate, since it is the method
// that was added last. The assertion that catches that is not "count > 0"; it is
// that obgw_wal_append_latency_ns_count equals Writer.Seq(), the log's own count of
// exactly the records that were appended. See TestAppendLatencyCountsEveryCommandKind.
type timedLog struct {
	inner matching.CommandLog
	hist  *observability.Histogram
}

var _ matching.CommandLog = (*timedLog)(nil)

// The measurement is written out in full at every method rather than hidden behind a
// defer, and that is not style. A deferred call carrying an argument allocates under
// the race detector, and an allocation assertion that has to be skipped under -race is
// an assertion that stops holding on the build most likely to be running in CI. Three
// lines, sixteen times, and TestAppendTimingAllocatesNothing holds everywhere.
//
// The interval covers the error return too: an append that failed still spent the
// time, and excluding failures would hide exactly the slow path an operator is looking
// for.

func (t *timedLog) AppendSubmit(at time.Time, o *types.Order) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendSubmit(at, o)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendCancel(at time.Time, orderID int64, userID string) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendCancel(at, orderID, userID)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendReduce(at time.Time, orderID, newQty int64, userID string) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendReduce(at, orderID, newQty, userID)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendReplace(at time.Time, orderID int64, userID string, replacement *types.Order) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendReplace(at, orderID, userID, replacement)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendCancelAll(at time.Time, userID string) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendCancelAll(at, userID)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendStop(at time.Time, o *types.StopOrder) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendStop(at, o)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendOCO(at time.Time, o *types.OCOOrder) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendOCO(at, o)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendIceberg(at time.Time, ib *types.IcebergOrder) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendIceberg(at, ib)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendPegged(at time.Time, p *types.PeggedOrder) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendPegged(at, p)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendTrailing(at time.Time, ts *types.TrailingStop) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendTrailing(at, ts)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendHalt(at time.Time) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendHalt(at)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendResume(at time.Time) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendResume(at)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendCancelOnly(at time.Time) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendCancelOnly(at)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendSetMark(at time.Time, price int64) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendSetMark(at, price)
	t.hist.Observe(time.Since(start))
	return seq, err
}

func (t *timedLog) AppendBust(at time.Time, tradeID int64, reason string) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendBust(at, tradeID, reason)
	t.hist.Observe(time.Since(start))
	return seq, err
}

// AppendSetPhase is the method the exhaustiveness assertion exists for. It was added
// last, it is the one docs/JOURNAL-COMPLETENESS.md §4.2 exists because of, and a
// decorator that forwarded it undecorated would leave every auction transition
// untimed while every other number on the page looked right.
func (t *timedLog) AppendSetPhase(at time.Time, phase matching.EngineState) (int64, error) {
	start := time.Now()
	seq, err := t.inner.AppendSetPhase(at, phase)
	t.hist.Observe(time.Since(start))
	return seq, err
}

// timedSink times one EventSink's OnEvents into a histogram, so the match stage
// can be split by sink (docs/STAGES.md §6). Two clock reads per batch, on the
// matching goroutine, like timedLog's per append.
type timedSink struct {
	inner matching.EventSink
	hist  *observability.Histogram
}

func (t *timedSink) OnEvents(evs []matching.Event) {
	start := time.Now()
	t.inner.OnEvents(evs)
	t.hist.Observe(time.Since(start))
}
