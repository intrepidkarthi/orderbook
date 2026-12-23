# Book Index — Where a Replay Spends Its Time After COMMAND-TIME

Status: **measuring — the prize is bounded on CI before any design** · Part of M11 in
[`PERFORMANCE-ROADMAP.md`](PERFORMANCE-ROADMAP.md) · Author: Karthikeyan NG ·
Last updated: 2026-12-23

Companion documents: [`BOOK-LADDER.md`](BOOK-LADDER.md) (the last structural change,
and the lesson that laptop A/B cannot resolve under 10%),
[`ACCOUNT-HINT.md`](ACCOUNT-HINT.md) and [`LAST-TRADE.md`](LAST-TRADE.md) (the method
used here: bound the prize on CI with a throwaway branch, rule written first).

---

## 1. The profile

`BenchmarkTapeReplay/sink=nil` on an M4, 800 replays of the 50,000-command bench tape,
`v0.32.0` (`8938310`). The raw profile is dominated by the runtime — `runtime.GC()` and
the order copy that each iteration does under `StopTimer` are still sampled — so it is
read with `-focus replayLoop`, which leaves the timed loop: 2.34 s.

| where | cum | share of the timed loop |
|---|---:|---:|
| `Engine.Match` | 1.88 s | 80% |
| `OrderBook.Add` | 0.64 s | 27% |
| … of which the duplicate-id check `ob.nodes.get(order.ID)` | 0.25 s | **11%** |
| … of which `perUser.intern` (a string map) | 0.13 s | 6% |
| … of which `ob.nodes.put` | 0.06 s | 3% |
| `orderIndex.get`, all callers | 0.30 s | 13% |

The duplicate check and the `put` that follows it walk the same bucket. The check costs
four times the put, which says what it is paying for: the first touch of a cold cache
line. Fibonacci hashing scatters sequential ids across the bucket array on purpose
(`index.go`), so consecutive orders never share a line, and a chained entry is its own
heap object, so a lookup can touch three lines — bucket, entry, node.

Allocations in the timed loop, per replay: ~3,400 book nodes and ~3,400 index entries
(a fresh engine growing to its peak resting count one object at a time), ~1,000 for the
map a fill-or-kill builds to reverse its makers (`match`, `makerOrders`), ~840
`MatchResult`s from `Replace`, ~360 trade-buffer growths.

`perUser.intern` is not a candidate: [`ACCOUNT-HINT.md`](ACCOUNT-HINT.md) §8 bounded it
on CI at 1–7%, under the bar.

## 2. The candidates

- **A. The duplicate-id check.** It guards `OrderBook.Add` against a supplied id that
  is already resting (`BOOK-LADDER.md` §5.2). For an id the engine has just minted from
  its own counter it cannot fire. Removing it for engine-minted ids, or fusing it with
  the `put` into one probe, are the designs; neither is drawn up until its bound is in.
- **B. Index locality.** Index sequential ids so that consecutive orders land on
  neighbouring buckets (the id's low bits), and in the full design store entries inline
  rather than as separate heap objects.
- **C. Node allocation in blocks**, so a growing book allocates nodes contiguously.
- **D. Reuse the fill-or-kill maker map** across commands.

C and D are small and are measured after A and B.

## 3. The rule, set before any data

For each of A and B, one throwaway branch that takes the cheapest possible form of the
change, correctness aside where it must be:

- **A-bound** (`index-bound-nodup`): `Add` skips the duplicate check entirely.
- **B-bound** (`index-bound-identity`): `orderIndex.index` returns `key & (len-1)`.

Each is dispatched to `bench-gate.yml` in `compare` mode against `main` **three
times**. A candidate goes on to a design only if its `TapeReplay/sink=nil` ratio is
**≤ 0.95 in all three**. One inconclusive run (the gate's own verdict) is replaced by
exactly one more; a second ends it as not shown. `MatchInto`, `CancelReplaceInto` and
`LevelChurn` are read for regressions but do not decide.

The real ITCH replay (`itch-ab.yml`) is run for a candidate that passes, before its
design is adopted, because [`BOOK-LADDER.md`](BOOK-LADDER.md) §6.9 showed a synthetic
tape can mislead about real flow.

## 4. Results

*Filled in as the dispatches complete.*
