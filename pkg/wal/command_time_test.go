package wal

import (
	"bytes"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/intrepidkarthi/orderbook/pkg/matching"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// Pinning tests for docs/COMMAND-TIME.md: a decision that compares against the clock
// must come out the same when the log is replayed later. Each drives a Runner over a
// real WAL against a stated clock, then recovers at a later instant and compares.

// stepClock is a clock the test sets and the Runner's goroutine reads.
type stepClock struct{ ns atomic.Int64 }

func newStepClock(t time.Time) *stepClock {
	c := &stepClock{}
	c.set(t)
	return c
}
func (c *stepClock) set(t time.Time)     { c.ns.Store(t.UnixNano()) }
func (c *stepClock) now() time.Time      { return time.Unix(0, c.ns.Load()).UTC() }
func (c *stepClock) add(d time.Duration) { c.ns.Add(int64(d)) }

var commandTimeStart = time.Date(2026, 7, 31, 9, 0, 0, 0, time.UTC)

func commandTimeOrder(t *testing.T, user string, side types.Side, price, qty int64, tif types.TimeInForce, expires time.Time) *types.Order {
	t.Helper()
	o, err := types.NewOrder(user, "X", side, types.OrderTypeLimit, price, qty, tif)
	if err != nil {
		t.Fatalf("NewOrder: %v", err)
	}
	o.ExpiresAt = expires
	return o
}

// liveThenRecover runs drive against a Runner logging to a fresh WAL with cfg, closes
// it, and recovers from the log alone under recoverCfg. It returns both engines'
// digests and the recovered engine.
func liveThenRecover(t *testing.T, cfg, recoverCfg matching.Config, drive func(r *matching.Runner)) (live, recovered string, eng *matching.Engine) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wal.log")
	w, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	r := matching.NewRunner(matching.RunnerConfig{Engine: cfg, Log: w})
	drive(r)
	live = digestRunner(t, r)
	r.Close()
	if err := w.Close(); err != nil {
		t.Fatalf("wal Close: %v", err)
	}
	eng, err = Recover(recoverCfg, filepath.Join(t.TempDir(), "no-snapshot.json"), path)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	return live, tapeDigest(t, eng), eng
}

// TestGTDTradeSurvivesReplayAfterItsDeadline is COMMAND-TIME defect 1. A GTD sell
// trades, and the venue restarts after the sell's deadline. Replay must not refuse the
// sell as expired, because live it was not: refusing it deletes a print the market saw
// and rests the buy that traded against it.
func TestGTDTradeSurvivesReplayAfterItsDeadline(t *testing.T) {
	clk := newStepClock(commandTimeStart)
	cfg := tapeCfg()
	cfg.Clock = clk.now

	live, recovered, eng := liveThenRecover(t, cfg, cfg, func(r *matching.Runner) {
		r.Process(commandTimeOrder(t, "mm", types.SideSell, 100, 10, types.TIFGoodTillDate, commandTimeStart.Add(30*time.Minute)))
		clk.add(time.Minute)
		if res := r.Process(commandTimeOrder(t, "taker", types.SideBuy, 100, 4, types.TIFGoodTillCancel, time.Time{})); len(res.Trades) != 1 {
			t.Fatalf("live: the buy made %d trades, want 1", len(res.Trades))
		}
		clk.add(time.Minute)
		r.Process(commandTimeOrder(t, "bidder", types.SideBuy, 99, 5, types.TIFGoodTillCancel, time.Time{}))
		clk.set(commandTimeStart.Add(2 * time.Hour)) // the restart, after the deadline
	})
	if live != recovered {
		bp, bq, _ := eng.BestBid()
		t.Errorf("recovery after the deadline diverged (recovered: %d trades, best bid %d x %d)\n  live      %s\n  recovered %s",
			eng.TakeSnapshot().TradeSeq, bp, bq, live, recovered)
	}
}

// TestDayDeadlineReplaysFromTheRecord is COMMAND-TIME defect 3. A DAY order's
// deadline is the session close it was accepted in. Replayed the next morning, under a
// SessionClose that now answers with the next close, it must keep yesterday's deadline
// and be gone, not come back alive until tonight.
func TestDayDeadlineReplaysFromTheRecord(t *testing.T) {
	today := commandTimeStart.Add(8 * time.Hour)
	tomorrow := today.Add(24 * time.Hour)
	clk := newStepClock(commandTimeStart)

	cfg := tapeCfg()
	cfg.Clock = clk.now
	cfg.SessionClose = func() time.Time { return today }
	recoverCfg := cfg
	recoverCfg.SessionClose = func() time.Time { return tomorrow }

	var dayID int64
	_, _, eng := liveThenRecover(t, cfg, recoverCfg, func(r *matching.Runner) {
		res := r.Process(commandTimeOrder(t, "mm", types.SideBuy, 99, 10, types.TIFDay, time.Time{}))
		if res.RejectionReason != nil {
			t.Fatalf("live: DAY order rejected: %v", res.RejectionReason)
		}
		dayID = res.Order.ID
		clk.set(tomorrow.Add(-9 * time.Hour)) // next morning, before the next close
	})
	eng.ExpireDue()
	if o, ok := eng.Book().Get(dayID); ok {
		t.Errorf("yesterday's DAY order is resting after recovery, deadline %s", o.ExpiresAt)
	}
}

// TestReduceAfterAnUnloggedExpiryReplays is COMMAND-TIME §4.4. The ticker that expires
// orders between commands is not journalled. Live, it expires a GTD order and a Reduce
// on that order then finds nothing. Replayed, the Reduce must find nothing too, which
// it does only if the Reduce itself expires due orders at its recorded instant.
func TestReduceAfterAnUnloggedExpiryReplays(t *testing.T) {
	clk := newStepClock(commandTimeStart)
	cfg := tapeCfg()
	cfg.Clock = clk.now

	live, recovered, _ := liveThenRecover(t, cfg, cfg, func(r *matching.Runner) {
		res := r.Process(commandTimeOrder(t, "mm", types.SideSell, 101, 10, types.TIFGoodTillDate, commandTimeStart.Add(30*time.Minute)))
		clk.set(commandTimeStart.Add(31 * time.Minute))
		r.ExpireDue() // the ticker: applied, not journalled
		clk.add(time.Minute)
		if _, err := r.Reduce(res.Order.ID, 4, "mm"); err == nil {
			t.Fatal("live: Reduce found an order the ticker had expired")
		}
	})
	if live != recovered {
		t.Errorf("a Reduce after an unlogged expiry replayed differently\n  live      %s\n  recovered %s", live, recovered)
	}
}

// TestARecordWithoutAnInstantReplaysAsBefore is COMMAND-TIME §7's "old logs". A record
// written with the zero instant has no "at" field, byte for byte the format every
// earlier build wrote, and replays against the clock exactly as those logs always did.
func TestARecordWithoutAnInstantReplaysAsBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.wal")
	w, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	cfg := tapeCfg()
	live := matching.NewEngine(cfg)
	for i, o := range []*types.Order{
		commandTimeOrder(t, "mm", types.SideSell, 100, 10, types.TIFGoodTillCancel, time.Time{}),
		commandTimeOrder(t, "taker", types.SideBuy, 100, 4, types.TIFGoodTillCancel, time.Time{}),
	} {
		if _, err := w.AppendSubmit(time.Time{}, o); err != nil {
			t.Fatalf("AppendSubmit %d: %v", i, err)
		}
		live.Process(o)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if bytes.Contains(raw, []byte(`"at":`)) {
		t.Error(`a record written with no instant carries an "at" field; it is not the old format`)
	}
	entries, err := ReadAll(path)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	for _, e := range entries {
		if e.At != 0 {
			t.Errorf("record %d decoded with At=%d, want 0", e.Seq, e.At)
		}
	}
	rec := matching.NewEngine(cfg)
	Restore(rec, entries)
	if got, want := tapeDigest(t, rec), tapeDigest(t, live); got != want {
		t.Errorf("a log with no instants replayed differently:\n  live      %s\n  recovered %s", want, got)
	}
}
