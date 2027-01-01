# Cross-Engine Comparison — Same Work, Checked, Then Timed

Status: **running on CI, dispatch only; step 1.5 of [`ADOPTION-PLAN.md`](ADOPTION-PLAN.md)** ·
Author: Karthikeyan NG · 2026-10-07

## 1. The question, and the one it refuses

**Asked:** on one tape of limit orders and cancels, do these engines produce the same
trades and the same final book as this one? For those that do, how long does each take
to replay the tape on the same machine in the same job?

**Refused:** "which engine is fastest". One tape, one shape of flow, one machine class,
a shared CI runner. The figures rank nothing outside this table, and the README says
so wherever it shows them. [`LANDSCAPE.md`](LANDSCAPE.md) §5 has the published numbers
and why they do not compare. This document exists because they do not.

## 2. The engines

| Engine | Language | Pinned at | Adapter |
|---|---|---|---|
| this one | Go | the commit under test | `cmd/xeng run` |
| [geseq/orderbook](https://github.com/geseq/orderbook) | Go | `088c6cf` (2026-07-25) | `bench/xeng/geseq` |
| [OrderBook-rs](https://github.com/joaquinbejar/OrderBook-rs) | Rust | `54df8eb` (2026-10-05), crate 0.15.0 | `bench/xeng/orderbook-rs` |
| [CppTrader](https://github.com/chronoxor/CppTrader) | C++ | `39421f5` (2026-09-09), gil modules pinned in `fetch.sh` | `bench/xeng/cpptrader` |

Each is pinned to one commit, recorded in its adapter's build file, and bumped
deliberately. All three are MIT. **None of their code is built or run on a maintainer's
machine.** Their source is read through the GitHub API, and every build and run happens
on CI.

## 3. The tape and the protocol

The tape is `bench-basic-v1.obt` ([`BENCH-GATE.md`](BENCH-GATE.md) §17): 50,000 limit
GTC submits and cancels. Every engine can express it, no account meets itself, and
every cancel that names an order comes from that order's owner.

**In.** `xeng export` renders it as lines, one per command:

```
N <count>
S <pos> <acct> <side> <price> <qty>      side 0 buy, 1 sell
C <pos> <acct> <target>                  cancel the order made at position target
```

**Out.** Each adapter prints, after its replay:

```
c <pos> <refused>                        one per command, in tape order
X <price> <qty> <maker> <taker> <B|S>    that command's trades, in the engine's order
L <pos> <side> <price> <qty> <filled>    the final book, read from the engine
E <last trade price> <trade count>
T <replay ns>
```

Orders are named by the tape position that made them, never by an engine's id.

**Folded by one encoder.** `benchgate.DigestText` turns any adapter's output into the
OBDG `core` chain (BENCH-GATE §3.1): refused-or-not per command, every trade, the final
book. It is the same chain the native driver writes. So a digest that differs comes
from the engine or its adapter, never from a second encoder. It is strict: a command
out of order, a trade naming a position that made no order, or a trade count that
disagrees with the trades printed is an error, not a mismatch.

**Checked to be sound.** Two tests in `cmd/xeng`:

- This engine, through the protocol, reproduces the committed `core` digest.
- Fourteen adapter mistakes, applied to a correct output, each either fail or change
  the digest. Among them: a reordered trade, a flipped aggressor, a dropped trade, two
  orders of one level out of priority order, a filled quantity lost.

## 4. Timing

- **The timed region is the replay loop only.** Input is parsed and orders are built
  before the clock starts. Output is recorded into preallocated memory inside it and
  printed after. Each adapter times itself with its language's monotonic clock.
- **One job, interleaved.** Every engine runs once per round, in a rotated order, for
  the same number of rounds, on the same runner. This is the bench gate's reason for
  interleaving (BENCH-GATE §5): a runner's speed drifts within a job, and a block of
  one engine's runs followed by a block of the next would time the drift.
- **Reported:** median, fastest and slowest replay over the rounds, per engine.
  Nothing is gated on time.
- **Only for engines that agree.** An engine whose digest differs in any round is
  listed with its digest and not timed. A time for different work is not a comparison.

## 5. What a figure here does not include, stated against each engine

- **Adapters pay for recording.** Each one appends every trade to an array inside the
  timed loop, because its output must be checked. An engine's own benchmarks may not.
- **Each engine runs the way its README presents it**, with defaults unless the
  adapter says otherwise. One engine's locking, decimal conversion or callback
  dispatch counts against it here, as it would for a user of it.
- **This engine runs with its defaults**, the same configuration the native digest
  driver uses, through `Engine.Match` and `Engine.Cancel`.
- Process start, input parsing and output printing are outside the timed region for
  everyone.

## 6. How it runs

`.github/workflows/xeng.yml` runs on dispatch only. It builds each adapter at its pinned
commit, exports the tape, runs the rounds, and writes `xeng table`'s output to the job
summary. Its outputs are uploaded as artifacts. One run produces the table that step
1.6 of the plan quotes, with its run link and the runner's CPU model.

## 7. Engines that disagree

A disagreement is a finding, not a failure of the job. The table records it. Before
anyone reads it as the other engine's bug, its adapter is checked first, against that
engine's documentation and the first command where the output departs. A confirmed
engine defect is reported upstream, with the command sequence, as flash1 does. An
adapter defect is fixed here, and the run is repeated.

## 8. What each adapter pays inside its timed loop

Read from each engine's source at its pin. A user of that engine pays the same.

- **This engine.** `Engine.Match` and `Engine.Cancel` with the default configuration:
  the self-trade check, the per-account open-order count, one wall-clock read per
  command (the default clock; a counter can be injected) and the
  trade list. Engine ids become positions after the clock stops.
- **geseq.** `AddOrder` and `CancelOrder` with a monotonic token per call, and an
  interface call per notification. Prices and quantities are fixed-point decimals,
  converted before and after timing. The order pool is prefilled at construction,
  before the clock starts.
- **OrderBook-rs.** `add_limit_order_with_user_and_result` and `cancel_order` on a book
  built for concurrent use: a read lock and per-level lock stripes on every submit, two
  wall-clock reads per submit, a UUID per trade, a cloned `TradeResult` per submit
  that trades, and `DashMap` updates for the order index. Its README offers no
  single-writer path.
- **CppTrader.** `MarketManager::AddOrder` and `DeleteOrder` with matching enabled.
  Each fill reaches the adapter as two `onExecuteOrder` callbacks (maker, then taker),
  which the adapter pairs. After every command the engine also runs its stop-order
  activation pass and its cross-book check, both empty on this tape.

The final book is read from each engine after the clock stops. geseq and OrderBook-rs
keep only an order's remaining quantity, so their adapters take the original from the
tape. CppTrader and this engine report both.

## 9. The first run

[Run 37588247202](https://github.com/intrepidkarthi/orderbook/actions/runs/37588247202),
2026-10-07, AMD EPYC 9V45 (4 vCPUs), 11 rounds interleaved:

| Engine | `core` digest | Median replay | Range |
|---|---|---|---|
| CppTrader | agrees | 3.15 ms | 2.90–3.29 |
| geseq | agrees | 4.25 ms | 3.76–5.28 |
| this engine | agrees | 12.22 ms | 9.94–13.87 |
| OrderBook-rs | agrees | 38.51 ms | 37.86–73.52 |

- **All four agree, on the first run, in every round.** Three engines built by other
  people, in three languages, produce the same 21,856 trades and the same 3,975-order
  final book as this one and as `refmatch`. That is the strongest outside evidence this
  repository has that its price-time matching is the ordinary kind.
- **On this tape this engine is about 3× slower than geseq and 4× slower than
  CppTrader.** Moving the adapter's id mapping out of the loop, as the others do it,
  saved about 0.5 ms locally. The gap is in the engine.
- **A second run, on the committed lockfiles**
  ([37588666344](https://github.com/intrepidkarthi/orderbook/actions/runs/37588666344),
  AMD EPYC 9V74 80-Core Processor, 4 vCPUs), agrees again: CppTrader 3.86 ms, geseq 4.56, this engine 12.69,
  OrderBook-rs 45.68. The order and the ratios hold; the absolute figures moved with
  the runner, which is why none of them is quoted alone.
- What the gap is made of is step 3.1's question, and this table does not answer it.

## 10. Where this engine's time goes (step 3.1)

Profiled 2026-10-07 on an Apple M4: `BenchmarkSelfReplay` in `cmd/xeng`, the same loop
§4 times, with the CPU profile cut to the timed region and the allocation profile at
rate 1.

| Share of the timed loop | What |
|---|---|
| ~40% | resting an order: `settle` and `OrderBook.Add`, of which a large part is allocating its book node and index entry |
| ~14% | one `time.Now` per command, by design (`nextID`): the engine stamps every order on intake. geseq reads no clock |
| ~17% | allocation and GC write barriers in general |
| ~15% | map lookups, including interning each order's user string |
| the rest | matching proper, cancels, the adapter's own bookkeeping |

**About 8,200 allocations per replay come from inside `Match`**: one book node and one
index entry for every order that comes to rest while the book grows to about 4,000.
The pools only refill from orders that have left. geseq avoids exactly this: its book
prefills a pool of 1 M orders at construction, before its adapter starts the clock.
This engine cannot be told to, so on this tape it pays for its pools in the timed loop.

Two things were tried and are not the gap. A forced GC before the clock moved the
median by 0.7 ms, and a 10× smaller index by 1.4 ms, both against about 8 ms. The book's
`RWMutex` barely shows.

**Decision.** Step 3.2 is M11 experiment 4's missing half, scoped to what the profile
shows: let a caller **prefill the book's node and index pools**
(`orderbook.Config.Prealloc`, default 0 so no existing user's memory changes). The
cross-engine adapter sets it, as geseq's does, and the run is repeated. The clock stays
as it is: it is a semantic choice, documented above, and a caller who needs no wall
time can already inject a counter.


## 11. Prefilled pools (step 3.2) — written before its code

- **The option.** `orderbook.Config.Prealloc` and `matching.Config.PreallocOrders` take
  a number of orders, N. At construction the book allocates N nodes and N index entries
  as two contiguous slabs, and puts them on its free lists. It also allocates
  min(N, 1024) price levels. The default, 0, changes nothing.
- **It is a pool, not a cap.** Past N the book allocates as it does today. `MaxOrders`
  still caps the book.
- **Tested.**
  - With `Prealloc` N, resting N orders allocates nothing beyond the orders
    themselves.
  - With the default, nothing changes: the existing allocation tests still hold.
  - Matching and recovery are untouched. The digests of both committed tapes are
    unchanged, and so is the differential harness.
- **Measured.**
  - Locally: base and head alternated (ABAB), the replay loop of
    `BenchmarkSelfReplay` with the adapter setting `PreallocOrders` to the tape's
    number of submits.
  - On CI: a cross-engine run beside the other three.
  - The bench gate judges the push, and its default-configuration benchmarks must not
    move.
- **Reported either way.** If the replay does not get faster, that is the finding, and
  the option stays only if it removes the allocations it promises.

**Result, 2026-10-07.**

- **The bench gate passed the change with nothing moved** ([37599489694](https://github.com/intrepidkarthi/orderbook/actions/runs/37599489694)). Every allocation count was unchanged, and the timed benchmarks sat at 0.99–1.01 of base: the default configuration is untouched, as intended.
- **Locally, with the adapter prefilling, the replay's median fell from 8.08 ms to
  6.75 ms**: 16%, with the old and new builds alternated fifteen times each on one M4.
  That is the clean figure for what this change did.
- **The cross-engine rerun**
  ([37600149500](https://github.com/intrepidkarthi/orderbook/actions/runs/37600149500))
  landed on an Intel Xeon 8370C, not the AMD EPYC of §9:

  | Engine | `core` | Median replay | Intel ÷ AMD (§9, run 2) |
  |---|---|---:|---:|
  | CppTrader | agrees | 4.67 ms | 1.21 |
  | geseq | agrees | 8.49 ms | 1.86 |
  | this engine | agrees | 15.46 ms | 1.22 |
  | OrderBook-rs | agrees | 57.41 ms | 1.26 |

  Against geseq the ratio reads 1.8× where §9 read 2.8×, but geseq alone slowed by
  1.86× on this CPU while the others slowed by about 1.2×. **Most of that narrowing is
  the machine, not this change**, and against CppTrader the ratio held at 3.3×. A
  cross-engine ratio is comparable only within one run, which is why §4 interleaves
  them.
- **What remains of the gap is the engine's per-command work, not its allocation.**
  The prefill removed what §10 said it would and bought 16%. Most of what §10's
  profile showed is still there: the intake clock read, the user-string interning,
  the self-trade and per-account checks. Each is a feature geseq does not have, so
  none is a free fix. Narrowing the gap further is a design question about those
  features' default cost, not a pooling question.

## 12. After the ladder (2026-10-27)

The book's price map went in v0.29.0 ([`BOOK-LADDER.md`](BOOK-LADDER.md)). Two runs on
AMD EPYC 7763 (4 vCPUs), 11 rounds interleaved, all four engines agreeing on `core`
([40479120157](https://github.com/intrepidkarthi/orderbook/actions/runs/40479120157),
[40479124484](https://github.com/intrepidkarthi/orderbook/actions/runs/40479124484)):

| Engine | Run 1 | Run 2 | This engine ÷ it |
|---|---:|---:|---|
| CppTrader | 4.87 ms | 4.74 ms | 2.51×, 2.47× |
| geseq | 6.44 ms | 6.08 ms | 1.90×, 1.93× |
| this engine | 12.24 ms | 11.72 ms | — |
| OrderBook-rs | 57.54 ms | 56.73 ms | 0.21×, 0.21× |

- **Against CppTrader the gap is about 2.5×**, from 3.9× in §9 and 3.3× after the
  prefill (§11). CppTrader is the reference to read: across the CPU models these runs
  have landed on, it slowed by about the same factor this engine did (§11's table,
  1.21 against 1.22), where geseq swung by 1.86.
- **Against geseq it reads 1.9×.** It is not comparable with §11's 1.8×, which came
  from an Intel runner on which geseq alone slowed by 1.86×. Within these two runs it
  is consistent.
- This CPU is neither of §9's or §11's, so the absolute figures are not compared across
  sections. As before, a ratio is read within one run.
- What remains is §11's list minus the price map: the intake clock read, the
  user-string interning (whose most that a hint could save was about 3% on CI,
  [`ACCOUNT-HINT.md`](ACCOUNT-HINT.md)), and the self-trade and per-account checks.

## 13. The runner's huge pages, and why the Go engines swung (2027-01-01)

**What was seen.** Two runs of 101 rounds put this engine at 4.7× and 4.5× CppTrader's
time, where §12 read 2.5× ([53111942762](https://github.com/intrepidkarthi/orderbook/actions/runs/53111942762),
[53113829404](https://github.com/intrepidkarthi/orderbook/actions/runs/53113829404)).
geseq, pinned to the same commit throughout, had slowed by more. CppTrader and
OrderBook-rs had not moved.

**What it was not.** One job on an AMD EPYC 9V45 replayed the same tape with v0.29.0,
with `main`, with both Go engines built by go1.27.1, with the collector off and with
each engine pinned to a core, 41 rounds each
([53116169155](https://github.com/intrepidkarthi/orderbook/actions/runs/53116169155)).
None of those brought the old ratio back.

**What it was.** The kernel's transparent huge pages. The same job changed that one
setting between rounds:

| Engine | `madvise`, as shipped | `always` | Page faults |
|---|---:|---:|---|
| CppTrader | 3.15 ms | 3.13 ms | 1,716 → 1,556 |
| geseq | 9.91 ms | 3.98 ms | 26,760 → 1,024 |
| this engine | 13.89 ms (4.4×) | 7.44 ms (2.4×) | 11,211 → 535 |
| this engine at v0.29.0 | 14.69 ms (4.7×) | 8.40 ms (2.7×) | 11,129 → 537 |

Each replay is a new process. Its heap is memory the kernel has not handed over yet, so
the timed loop pays for a page fault at each first touch: 4 KB at a time under
`madvise`, 2 MB at a time under `always`. Go's heap does not ask for huge pages, so it
gets them only under `always`.

**What that says about the earlier sections.** At `always` the ratio is §12's, so the
runs of October 7 to 27 most likely had it. That is an inference: no run recorded the
setting. It also explains the re-run of 2026-10-30, which the README had set aside as
"the runner and not the code" without knowing which part of the runner.

**What changed.** The workflow runs the whole comparison at both settings, sets them
itself, and prints the one the image shipped with. Its first run
([53118541485](https://github.com/intrepidkarthi/orderbook/actions/runs/53118541485),
Intel Xeon 8573C, 51 rounds each, all four agreeing on `core`):

| Engine | `madvise` | `always` |
|---|---:|---:|
| CppTrader | 4.86 ms | 4.90 ms |
| geseq | 16.11 ms | 8.88 ms |
| this engine | 21.79 ms (4.5×) | 14.12 ms (2.9×) |
| OrderBook-rs | 61.71 ms | 61.85 ms |

Neither column is the true one. A replay that lasts milliseconds measures a process
starting up as much as an engine matching, and an engine that stays up has touched its
memory already: under sustained load the setting is worth about 5%
([`CONFIG.md`](CONFIG.md#the-go-runtime)). Faulting the pools in before the clock starts
would take this out of the measurement, and is the next step here.
