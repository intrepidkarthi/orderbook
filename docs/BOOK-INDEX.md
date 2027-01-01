# Book Index — Where a Replay Spends Its Time After COMMAND-TIME

Status: **closed, not merged** — the dense index (§5) is 26–34% faster on the engine tape and failed the real-flow rule twice; the maintainer declined to accept the trade (§6.3). A version without the branch failed it again and showed no gain under steady load (§9) · Part of M11 in
[`PERFORMANCE-ROADMAP.md`](PERFORMANCE-ROADMAP.md) · Author: Karthikeyan NG ·
Last updated: 2027-01-01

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

## 4. The bounds, measured (2026-12-23)

Three `bench-gate.yml` dispatches per branch in `compare` mode, base `49207e2`
(`main`). Allocations and digests were identical in every run. Median ratios
(head ÷ base):

**A-bound** (`index-bound-nodup`, head `8119793`):
[51270933614](https://github.com/intrepidkarthi/orderbook/actions/runs/51270933614),
[51270943285](https://github.com/intrepidkarthi/orderbook/actions/runs/51270943285),
[51270953154](https://github.com/intrepidkarthi/orderbook/actions/runs/51270953154)

| Benchmark | Run 1 (EPYC 9V45) | Run 2 | Run 3 (EPYC 9V74) |
|---|---:|---:|---:|
| `TapeReplay/sink=nil` | 0.980 | 0.986 | 1.004 |
| `Engine_MatchInto` | 1.001 | 0.979 | 0.989 |
| `Engine_CancelReplaceInto` | 0.992 | 1.013 | 1.009 |
| `OrderBook_LevelChurn` | 1.004 | 1.000 | 0.997 |

**A fails the rule.** Removing the check entirely saves 0–2%. The M4 profile charged
it 11% because it was the *first* touch of the bucket's cache line; without it, the
`put` that follows takes the same miss. The check is not the cost; the miss is.

**B-bound** (`index-bound-identity`):
[51270962920](https://github.com/intrepidkarthi/orderbook/actions/runs/51270962920),
[51270973212](https://github.com/intrepidkarthi/orderbook/actions/runs/51270973212),
[51270983962](https://github.com/intrepidkarthi/orderbook/actions/runs/51270983962)

| Benchmark | Run 1 (EPYC 7763) | Run 2 (EPYC 9V74) | Run 3 (EPYC 9V74) |
|---|---:|---:|---:|
| `TapeReplay/sink=nil` | **0.716** | **0.702** | **0.646** |
| `Engine_MatchInto` | 0.954 | 1.003 | 0.987 |
| `Engine_CancelReplaceInto` | 0.894 | 0.888 | 0.910 |
| `OrderBook_LevelChurn` | 0.976 | 0.981 | 0.976 |

**B passes the rule by a wide margin**: the tape replays 28–35% faster, the
cancel-replace churn 9–11%, and nothing regresses. Indexing sequential ids by their low
bits puts consecutive orders on neighbouring buckets, and — because a fresh book
allocates its index entries in the same order — on neighbouring entries too. That is
the miss A could not remove.

### 4.1 Real order flow decides whether B is designed (rule before data)

The bench tape's ids are the engine's own counter: dense and sequential, the best case
for B. Real ids are not always that, and the risk B carries is the one Fibonacci
hashing was chosen to avoid — ids that share low bits chain in one bucket.

- **Data and method:** as [`BOOK-LADDER.md`](BOOK-LADDER.md) §6.9 — the first 50 M
  messages of `01302019.NASDAQ_ITCH50.gz`, every stock's book built by `itchbook
  -replays 3` from in-memory messages, ten ABBA pairs per run. `pkg/itch` books carry
  NASDAQ's order reference numbers, so this is the index under real, exchange-assigned
  ids.
- **Arms:** base `49207e2` (`main`), head the B-bound branch.
- **Rule:** B goes on to a design if the median paired ratio is **≤ 1.00 in all three
  runs** and both arms build byte-identical books. A ratio above 1.00 in any run means
  real ids cluster under low-bit indexing, and the design must address that before it
  is measured again.

### 4.2 Real order flow, measured (2026-12-23): B as bounded is not adopted

Three `itch-ab.yml` dispatches, base `49207e2`, head the B-bound branch, 50 M messages
of `01302019.NASDAQ_ITCH50.gz`, ten ABBA pairs each
([51272188184](https://github.com/intrepidkarthi/orderbook/actions/runs/51272188184),
[51272198706](https://github.com/intrepidkarthi/orderbook/actions/runs/51272198706),
[51272209409](https://github.com/intrepidkarthi/orderbook/actions/runs/51272209409)):

| Run | Base, ns/message | B, ns/message | Median of 20 paired ratios | Range |
|---|---:|---:|---:|---|
| 1 | 4.65 | 4.98 | **1.074** | 1.019-1.119 |
| 2 | 4.07 | 4.42 | **1.052** | 0.918-1.238 |
| 3 | 6.16 | 6.38 | **1.044** | 0.958-1.184 |

Both arms built identical books. **§4.1's rule fails: B is 4–7% slower on real ids**,
against 28–35% faster on the bench tape. The tape's ids are one engine's dense counter;
a `pkg/itch` book's ids are NASDAQ's reference numbers, assigned across every stock at
once, so each book sees a sparse, irregular subsequence. Low bits then buy no locality,
and whatever regularity the exchange's numbering has shows up as uneven buckets that
Fibonacci hashing used to smooth over.

So the 30% is real, and it belongs to *engine-assigned* ids, which is what every venue
built on the engine uses. The design this points to keeps Fibonacci hashing for ids a
caller supplies and indexes the engine's own ids by their low bits — the engine knows
which ids it minted. That is a design with its own measurement under §3 and §4.1 again,
and it is the next step here. The two throwaway branches stay as the record of what
was measured.

## 5. The design: the book that knows its ids are dense says so

`orderbook.Config` gains one field, appended:

```go
// DenseIDs says this book's order ids come from one increasing counter, as the
// engine's do (ComposeID puts the shard in the high bits and the counter in the
// low), so the index uses their low bits: consecutive orders land on neighbouring
// buckets. Leave it false for ids someone else assigns — an exchange feed's order
// references, say — which Fibonacci hashing spreads evenly. Wrong either way it is
// slower, never incorrect.
DenseIDs bool
```

`matching.NewEngine` sets it; nothing else does, so `pkg/itch` books and any embedder
that builds an `OrderBook` keep today's hashing. `orderIndex` carries the mode and picks
the index function once per lookup on a field it already loads. No public behaviour
changes; a wrong setting costs time, not correctness, and a test says so by running the
same churn through both modes against both id patterns and comparing books.

What it does not do: defend against ids chosen to collide. The engine mints its own
ids, so for the one book that sets the flag that is not an input anyone controls.

### 5.1 The rule, set before the design is measured

The same two as §3 and §4.1, against `main`, three dispatches each:

- `bench-gate.yml` `compare`: `TapeReplay/sink=nil` **≤ 0.95 in all three**, and none
  of `MatchInto`, `CancelReplaceInto`, `LevelChurn` fails.
- `itch-ab.yml`: **≤ 1.00 in all three**, identical books. The ITCH books do not set
  the flag, so this checks that choosing the mode costs real flow nothing.

Both pass, it merges. Either fails, it does not, and §6 says why.

## 6. The design, measured (2026-12-23)

Branch `book-index-dense`, head `97bf87b`, base `822d74a` (`main`).

**`bench-gate.yml`, three dispatches**
([51279517304](https://github.com/intrepidkarthi/orderbook/actions/runs/51279517304),
[51279527498](https://github.com/intrepidkarthi/orderbook/actions/runs/51279527498),
[51279538516](https://github.com/intrepidkarthi/orderbook/actions/runs/51279538516)),
median ratios, allocations identical:

| Benchmark | Run 1 (EPYC 9V45) | Run 2 (EPYC 9V74) | Run 3 (EPYC 7763) |
|---|---:|---:|---:|
| `TapeReplay/sink=nil` | **0.661** | **0.735** | **0.705** |
| `Engine_MatchInto` | 0.956 | 0.990 | 0.995 |
| `Engine_CancelReplaceInto` | 0.942 | 0.909 | 0.905 |
| `OrderBook_LevelChurn` | 0.985 | 1.004 | 1.008 |
| `OrderBook_CancelReplace` (not gated) | 0.911 | 1.009 | 1.088 |

The first half of §5.1 passes: the tape replays 26–34% faster, every gated benchmark
passes, and none fails.

**`itch-ab.yml`, three dispatches**
([51279549045](https://github.com/intrepidkarthi/orderbook/actions/runs/51279549045),
[51279559456](https://github.com/intrepidkarthi/orderbook/actions/runs/51279559456),
[51279570901](https://github.com/intrepidkarthi/orderbook/actions/runs/51279570901)):

| Run | Base, ns/message | Head, ns/message | Median of 20 paired ratios | Range |
|---|---:|---:|---:|---|
| 1 | 4.20 | 4.25 | 1.005 | 0.849-1.139 |
| 2 | 4.67 | 4.63 | 0.996 | 0.951-1.137 |
| 3 | 3.94 | 3.94 | 1.004 | 0.961-1.061 |

Identical books in every run. **The second half of §5.1 fails as written**: two runs
of three are above 1.00, by 0.4% and 0.5%.

### 6.1 The rule was set below what the measurement resolves; restated before new data

The ITCH books do not set `DenseIDs`, so what this half measures is the cost of one
predictable branch per index lookup. Every run's own paired ratios spread across
roughly ±10%, and the three medians sit within 0.5% of 1.00 on both sides. A rule of
"≤ 1.00 in all three" asks a no-cost change to come out *faster* than an unchanged
path in every run, which a noisy measurement of equal things fails about seven times
in eight. That is the rule's fault, and it is recorded here rather than quietly
loosened, because changing a rule after seeing the data it judges is the thing these
documents exist to stop.

As in [`SNAPSHOT-COPY.md`](SNAPSHOT-COPY.md), the rule is restated in writing before
any new data, and fresh dispatches decide:

- **Restated rule:** three **new** `itch-ab.yml` dispatches, same arms. The design
  merges if the median paired ratio is **≤ 1.01 in all three** and the books are
  identical. A 1% allowance is the smallest that a measurement of two equal builds
  passes reliably at this spread, and it is far below the 4–7% that §4.2 caught.
- The six runs above are not reused: they decided the restatement, so they cannot also
  decide the result.

### 6.2 The restated rule, measured (2026-12-23): not merged

Three fresh `itch-ab.yml` dispatches, same arms
([51281493518](https://github.com/intrepidkarthi/orderbook/actions/runs/51281493518),
[51281503753](https://github.com/intrepidkarthi/orderbook/actions/runs/51281503753),
[51281513677](https://github.com/intrepidkarthi/orderbook/actions/runs/51281513677)):

| Run | Base, ns/message | Head, ns/message | Median of 20 paired ratios | Range |
|---|---:|---:|---:|---|
| 1 | 10.34 | 10.34 | 1.000 | 0.978-1.039 |
| 2 | 4.72 | 4.72 | 0.999 | 0.949-1.044 |
| 3 | 4.25 | 4.30 | **1.012** | 0.886-1.200 |

Identical books. **§6.1's rule fails: run 3 is 0.2% over 1.01.** The branch is not
merged, and the rule is not restated a second time: one restatement before fresh data
is the precedent, and a second would be moving the line until the change passes.

What the nine real-flow medians say, for whoever decides next: 1.005, 0.996, 1.004,
1.000, 0.999, 1.012 for the design (median 1.002), against an engine-tape gain of
26–34%. The cost on books that do not set `DenseIDs` is one predictable branch per
lookup, and these numbers cannot tell it from zero; they also cannot prove it is
zero. Merging on that is a judgement about a trade, not a measurement passing a rule,
and it is the maintainer's to make, not this document's.

Two ways the next attempt could remove the question rather than argue it: give the
engine's book an index type of its own, chosen at construction, so the hashed path is
byte-for-byte today's code and the real-flow check measures nothing changed; or accept
the trade explicitly, in writing, as a decision with the numbers above attached.

### 6.3 Decision (2026-12-23): not merged

The maintainer declined to accept the trade. `book-index-dense` stays unmerged as the
record of the design and its measurements, with the two bound branches. The engine's
index keeps Fibonacci hashing for every book. If a later design can give the engine's
book its own index without touching the hashed path at all, §5.1 is the rule it is
measured against, with §6.1's 1.01.

## 7. The small candidates

### 7.1 D: one fill-or-kill maker map (adopted)

Every walk for a fill-or-kill order allocated a map of the makers it traded against, so
a failed order could be reversed. The map's whole lifetime is one `settle` call —
filled by the walk, read by the reversal, and no other walk can start before `settle`
returns, because stop cascades run after it — so the engine now keeps one and clears
it (`fokMakerMap`). On the bench tape: **9,055 → 8,049 allocations and 481 KB → 385 KB
per replay**, measured deterministically by `-benchmem`. Allocation counts do not need
the timing rules above: the gate checks them exactly.

## 8. Beyond the book: what a venue's sinks cost

The tape benchmarks time the bare engine. A venue built like `cmd/obgw` attaches four
sinks to it, on the matching goroutine, through one `MultiSink`: the client-id index,
the order-entry publisher, the market-data feed and the metrics collector.
[`STAGES.md`](STAGES.md) §7 measured them in a live soak; nothing measured them on the
tape. An exploratory benchmark (the tape through exactly `obgw`'s stack, one sink at a
time, M4, 40 replays each) gave:

| Sinks | ms / replay | ns / command | allocs / replay |
|---|---:|---:|---:|
| none (`TapeReplay/sink=nil`) | 4.3 | 86 | 8,049 |
| client-id index | 4.7 | 93 | 8,057 |
| metrics collector | 5.3 | 107 | 8,060 |
| order-entry publisher, pump draining | 11.2 | 223 | 95,587 |
| **market-data feed** | **15.9** | **317** | **122,593** |
| all four, pump draining | 26.6 | 532 | 230,680 |
| all four, pump stalled | 632 | 12,633 | 177,667 |

The venue path is six times the engine, and the feed alone is the largest piece. The
last row is §8.2.

### 8.1 The feed allocated three times per batch (fixed)

`L2Feed.flush` built a fresh key slice, sorted it with `sort.Slice` — whose swapper is
reached through reflection and allocates — and `Feed.OnEvents` took the deltas with
`Drain`, which hands its buffer away so the next batch's `append` started from nil.
Now the key slice is reused, the sort is `slices.SortFunc` with the same ordering, and
`Feed` drains into its own reused buffer through an unexported `drainInto`; the public
`Drain` keeps its contract. Feed-only replay: **122,593 → 8,316 allocations, 5.5 MB →
1.2 MB**, 15.9 → 13.2 ms. `TestFeedPublishesWithoutAllocating` holds a place-and-cancel
through an engine publishing to a `Feed` at zero allocations; with `Drain` put back it
measures 2.

What remains of the feed's cost is its maps — the live-order map and the two level maps
— touched several times per event. That is the next thing to measure here.

### 8.2 The publisher shifted its whole queue on every batch (fixed)

`Publisher` queues events between the matcher and the pump, and drops the oldest once
the pump is `maxDepth` behind. It did so by shifting the queue down on every batch: with
`obgw`'s 32,768-event queue full, each command copied all of it, on the matching
goroutine, exactly when the venue was already in trouble. That is the stalled row above.

Two changes. The queue now runs to twice `maxDepth` and is cut back to `maxDepth` in one
shift, so a drop costs O(1) per event. And an event's order and trade are copied into the
queue's own slot, in two buffers the matcher and the pump swap, instead of onto the heap.

The same exploratory benchmark before and after, on a 2-vCPU Linux cloud VM (amd64, Go
1.27.5, 5 replays, median of 3; not comparable with the M4 table above):

| Sinks | ms / replay | allocs / replay |
|---|---:|---:|
| order-entry publisher, pump draining | 35.3 → 41.3 | 94,042 → 31,064 |
| all four, pump draining | 58.4 → 56.3 | 97,069 → 37,631 |
| **all four, pump stalled** | **5,569 → 83.6** | **63,191 → 8,148** |

The stalled case is about 67 times faster. The draining case is not faster: the
differences there are within what this VM's runs vary by, and an M4 run is still owed.

The price is memory. A queue slot is 528 bytes and the buffers keep their size, so a
publisher that has once fallen fully behind holds up to 2 × 65,536 slots, about 69 MB
per symbol at `obgw`'s depth. A stalled queue also holds up to twice as many events
before it drops any. `TestAStalledPumpShiftsTheQueueRarely` counts the cuts; with the old
condition put back it fails at every depth.

## 9. The dense index again, without the branch (2027-01-01)

### 9.1 The design

§6 left two ways forward: an index of its own for the engine's book, or accepting the
trade. This is a third. What §5 cost the hashed path was a branch in every lookup, and
the branch is not needed. The index of a key is

```
(key * mult) >> shift          shift = 64 - log2(buckets)
```

With `mult = 2^64/φ` that is Fibonacci hashing, as today. With `mult = 1 << shift` the
multiplication moves the key's low bits to the top and the shift brings them back, which
is the low-bit index of §5. **Both modes run the same instructions on different data.**

`orderbook.Config.DenseIDs` and its use by `matching.NewEngine` are §5's. What changes
for a book that does not set it: the multiplier is loaded from the index, beside the
shift it already loads, where it was a constant in the code. So this does **not** meet
§6.3's condition that the hashed path be left alone entirely, and it has to pass the
measurement instead.

§5 said colliding ids are "not an input anyone controls". Not quite: a client that
cancels all but one order in every `buckets` leaves ids that share a bucket. That is
131,072 accepted orders for each extra link at the default size, and only if nobody else
trades in between, so the orders themselves cost a venue far more than the link does.

### 9.2 The rule, set before any CI data

§5.1's rule with §6.1's allowance, unchanged, against `main` at `81c90c6`, three new
dispatches of each:

- `bench-gate.yml` `compare`: `TapeReplay/sink=nil` **≤ 0.95 in all three**, and none of
  `MatchInto`, `CancelReplaceInto`, `LevelChurn` fails.
- `itch-ab.yml`: median paired ratio **≤ 1.01 in all three**, identical books. With 20
  ABBA pairs rather than 10, because §6.2's third run missed by 0.2% with pairs that
  ranged from 0.886 to 1.200. The threshold stays where it was.

Both pass, it is proposed for merging. Either fails, it is not, and this section says so.
None of §6's runs count towards it.

### 9.3 Measured (2027-01-01): not merged

Branch `perf/dense-index`, head `64ec823`.

**`bench-gate.yml`**
([53139594145](https://github.com/intrepidkarthi/orderbook/actions/runs/53139594145),
[53139605268](https://github.com/intrepidkarthi/orderbook/actions/runs/53139605268),
[53139616199](https://github.com/intrepidkarthi/orderbook/actions/runs/53139616199)),
median ratios, allocations identical:

| Benchmark | Run 1 (Xeon 6975P-C) | Run 2 (Xeon 8573C) | Run 3 (EPYC 9V45) |
|---|---:|---:|---:|
| `TapeReplay/sink=nil` | **0.732** | **0.740** | **0.747** |
| `Engine_MatchInto` | 0.893 | 0.919 | 0.998 |
| `Engine_CancelReplaceInto` | 0.957 | 0.954 | 0.933 |
| `OrderBook_LevelChurn` | 1.008 | 1.012 | 1.005 |

The first half passes.

**`itch-ab.yml`**, 20 ABBA pairs each, identical books
([53139596140](https://github.com/intrepidkarthi/orderbook/actions/runs/53139596140),
[53139607100](https://github.com/intrepidkarthi/orderbook/actions/runs/53139607100),
[53139618132](https://github.com/intrepidkarthi/orderbook/actions/runs/53139618132)):

| Run | Base, ns/message | Head, ns/message | Median of 40 paired ratios | Range |
|---|---:|---:|---:|---|
| 1 | 10.23 | 10.27 | 1.006 | 0.965-1.043 |
| 2 | 9.58 | 9.59 | 1.001 | 0.964-1.035 |
| 3 | 4.62 | 4.73 | **1.017** | 0.933-1.091 |

**The second half fails: run 3 is over 1.01.** Removing the branch did not remove the
cost, if there is one to remove. By the rule, it is not merged.

### 9.4 The gain does not show under steady load either

This is the better reason. `cmd/obsustain` runs one engine for a while with 20,000 orders
resting. Base and head alternated on a 2-vCPU VM:

| Flow | p50, base → head | Commands a second |
|---|---|---:|
| cancels drawn from the whole book, `GOGC=100`, 3 pairs | 216 → 220 ns | -3.0% |
| the same, `GOGC=800`, 4 pairs | 248 → 240 ns | -0.8% |
| nine cancels in ten among the last 500 orders, `GOGC=800`, 4 pairs | 204 → 200 ns | +1.0% |

None of these is a 26% gain, and none is clearly a gain. (The last row used a patched
copy of the tool.) The likely explanation was that the tape starts a new engine for every
replay, so that the gain would be in touching the index's memory for the first time. **It
is not that**: replaying the tape on an engine that had already taken 300,000 orders
still gave 0.82, against 0.79 on a new one on the same machine. What the tape has and
steady flow lacks is not established. It holds 3,400 orders rather than 20,000 and aims
three cancels in four at the last 24 commands.

**What follows.** `TapeReplay` can show a large gain that a longer run on a larger book
does not. §3's rule had only the tape; a later candidate for the match path should have
to show its gain on both.
