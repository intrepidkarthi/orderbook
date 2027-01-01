# Configuration reference

Every knob the engine exposes, what it does, its default, how it's validated, and
— importantly — **what the matching core deliberately does *not* do**. The core
owns matching; risk, fees, credit, auth, persistence backends, and rate limits
belong to the layers around it (see [INTEGRATION.md](INTEGRATION.md)). Drawing
that boundary sharply is a deliberate design choice, not an omission.

Prices are **integer ticks** and quantities **integer lots** (`int64`)
everywhere inside the engine. Human decimals are converted only at the boundary,
by an [`Instrument`](#typesinstrument--the-priceqty-grid). See
[SPEC.md §6.1](SPEC.md#61-price--quantity--int64-ticks--lots-decimal-at-the-edge)
for the rationale, and the generated
[API reference on pkg.go.dev](https://pkg.go.dev/github.com/intrepidkarthi/orderbook)
for exact type and method signatures.

---

## `types.Instrument` — the price/qty grid

`types.Instrument` defines a symbol's tick/lot grid and converts decimals ⇄
integers. Construct it once per symbol and reuse it.

```go
inst := types.NewInstrument("BTC-USD", dec("0.01"), dec("0.001"))
```

| Field | Type | Purpose | Default | Validation |
|-------|------|---------|---------|------------|
| `Symbol` | `string` | Book identity | — | non-empty (by convention) |
| `TickSize` | `decimal.Decimal` | Smallest price increment | `1` if zero | positive |
| `LotSize` | `decimal.Decimal` | Smallest quantity increment | `1` if zero | positive |

**Choosing tick/lot.** Match the venue you model: BTC-USD is often `0.01` /
`0.00000001`; an equity is `0.01` / `1`; a futures contract `0.25` / `1`. A price
of `30000.50` on a `0.01` tick becomes `3000050` ticks; a size of `0.25` on a
`0.001` lot becomes `250` lots. A client's
value that is not on the grid is refused, not rounded (`NewOrder`, `PriceToTicksExact`,
`QtyToLotsExact`).

**Conversion methods** (the only place decimals touch the engine):

| Method | Returns |
|--------|---------|
| `PriceToTicksExact(decimal) (int64, error)` | price → ticks; `ErrOffGrid` or `ErrGridOverflow` if it does not fit |
| `PriceToTicks(decimal) int64` | price → nearest tick, clamped to int64; for display and market data, not orders |
| `TicksToPrice(int64) decimal` | ticks → price |
| `QtyToLotsExact(decimal) (int64, error)` | quantity → lots, refused as above |
| `QtyToLots(decimal) int64` | quantity → nearest lot, clamped to int64 |
| `LotsToQty(int64) decimal` | lots → quantity |
| `NewOrder(user, side, type, price, qty decimal, tif) (*Order, error)` | build an order from decimals, by the exact conversions |

> If you already think in ticks/lots, skip the Instrument and call
> `types.NewOrder(user, symbol, side, type, priceTicks, qtyLots, tif)` directly.

---

## `matching.Config` — engine policy

Passed to `matching.NewEngine(cfg)`. `matching.DefaultConfig(symbol)` fills sane
defaults.

| Field | Type | Purpose | Default | Notes |
|-------|------|---------|---------|-------|
| `Symbol` | `string` | Book identity | — | one engine per symbol |
| `SelfTradePrevention` | `SelfTradePrevention` | What happens when an order would match the **same `UserID`** | `STPCancelNewest` | see below |
| `MaxOrders` | `int` | Capacity; further inserts return `ErrOrderBookFull` | `100_000` | 0 → default |
| `PriceBand` | `decimal.Decimal` | Circuit-breaker collar: reject a **limit** priced more than this fraction from the last trade (e.g. `0.10` = ±10%) | `0` (disabled) | decimal, cold path only |
| `ProRata` | `bool` | Size-proportional allocation at a price level instead of FIFO price-time | `false` (FIFO) | see below |
| `Clock` | `func() time.Time` | Timestamp source for orders/trades/snapshots | `nil` → `time.Now` | inject a deterministic clock for byte-identical replay |
| `DisabledClasses` | `[]OrderClass` | Advanced order families to reject with `ErrOrderTypeDisabled` (`ClassStop`/`Iceberg`/`Pegged`/`OCO`/`Trailing`) | `nil` (all enabled) | feature-flag off a risky exotic type without a redeploy |
| `Guardrail` | `Guardrail` | Self-output tripwire: trip to `Halted` when trades/notional in `Window` exceed `MaxTrades`/`MaxNotional` | zero (disabled) | guards the engine's *own* output (the Knight lesson) |
| `EventSink` | `EventSink` | Receives the ordered, sequence-numbered event stream (`Accepted`/`Rejected`/`Trade`/`Canceled`) | `nil` (no events) | non-blocking; the seam for market-data/drop-copy/recovery adapters |
| `MaxOrderQty` | `int64` | Reject any single order larger than this many lots (`ErrOrderExceedsMaxQty`) | `0` (disabled) | fat-finger cap; `Privileged` exempt |
| `MaxOrderNotional` | `int64` | Reject any single **limit** order with `price×qty` over this (`ErrOrderExceedsMaxNotional`) | `0` (disabled) | fat-finger cap; overflowing notional always rejected (`ErrNotionalOverflow`) |
| `MinRestingTime` | `time.Duration` | A resting book order cannot be cancelled until it has rested this long (`ErrCancelTooSoon`) | `0` (disabled) | anti-spoofing; `Privileged` exempt; bypassed on replay |
| `MaxMarkStep` | `decimal.Decimal` | Reject a `SetMarkPrice` update jumping more than this fraction from the current mark (`ErrMarkStepTooLarge`) | `0` (disabled) | anti oracle-pump (single jump); first mark and clearing to 0 always accepted |
| `MinMarkDepth` | `int64` | Reject a `SetMarkPrice` move to a price not backed by this many resting lots within `MarkDepthBand` (`ErrMarkDepthTooThin`) | `0` (disabled) | anti oracle-pump (patient drag); depth-backed complement to `MaxMarkStep` |
| `MarkDepthBand` | `decimal.Decimal` | Fraction around a proposed mark within which `MinMarkDepth` depth is counted | `0` → `MaxMarkStep`, then `PriceBand`, else whole book | e.g. `0.02` = ±2% |
| `IcebergPeakJitter` | `decimal.Decimal` | Vary each refilled iceberg slice by up to ±this fraction of the display size | `0` (fixed peak) | anti-sniffing; deterministic in (order id, refill count) — replay-exact |
| `MinOrderQty` | `int64` | Reject an order below this many lots (`ErrOrderBelowMinQty`) | `0` (disabled) | dust floor; `Privileged` exempt |
| `MinOrderNotional` | `int64` | Reject a **limit** order with `price×qty` below this (`ErrOrderBelowMinNotional`) | `0` (disabled) | dust floor; `Privileged` exempt |
| `MaxOrdersPerAccount` | `int` | Cap resting orders per `UserID`; a submit over the cap is rejected (`ErrTooManyOrders`) | `0` (disabled) | resource-exhaustion guard; `Privileged` exempt |
| `DedupClientOrderIDs` | `int` | Reject a duplicate `(UserID, ClientOrderID)` among the last N accepted keys (`ErrDuplicateClientOrderID`) | `0` (disabled) | near-term replay guard; empty ids skip; recorded on accept; **runs on replay too** |
| `MaxForceTradeQty` | `int64` | Cap a single `ForceTrade` (liquidation/ADL) print (`ErrForceTradeTooLarge`) | `0` (disabled) | forces chunked liquidation |
| `BandBreachPause` | `time.Duration` | A price-band breach escalates to a timed `Halted` pause that auto-resumes after this long | `0` (bare reject) | LULD-style pause-and-reopen; emits `HALTED`/`RESUMED` |

See [THREAT-MODEL.md](THREAT-MODEL.md) for the attacks these controls address
and the real enforcement cases behind each.

### Operational states & determinism (Phase A)

- **Injectable clock.** The engine is the sole timestamp authority: it stamps
  order/trade/snapshot times from `Config.Clock`. Injecting a deterministic clock
  makes replay byte-identical down to the timestamps — the "no wall clock in the
  state transition" rule. Default is real time.
- **Degraded states.** `Engine.State()` is one of `StateOpen`, `StateCancelOnly`
  (cancels accepted, new liquidity rejected with `ErrNewOrdersHalted`), or
  `StateHalted` (everything rejected). Drive with `Halt()` / `SetCancelOnly()` /
  `Resume()` (also on `Runner`) — the cancel-only → auction → full recovery path
  real venues use.
- **Feature-flagged order types.** Any advanced family in `DisabledClasses` is
  rejected at entry, so one buggy exotic type can be switched off without downing
  the venue.
- **Self-output guardrail.** An optional cap on the engine's own trade/notional
  output per window that trips it to `Halted`.

### Pre-trade risk & anti-manipulation controls

Opt-in admission controls (all default to disabled) — enforced on the cold reject
path, so the zero-alloc hot path is untouched, and `Privileged` (liquidation/ADL)
orders are exempt from the caps and the resting-time floor. Each maps to a named
enforcement case in [THREAT-MODEL.md](THREAT-MODEL.md).

**Two things about *when* they run, both of which are easy to assume wrongly:**

- The size, notional and account controls run on **deterministic replay as well as
  live ingress**, and that is not an oversight to be tidied up. The journal is
  written write-ahead, so it records commands as SUBMITTED — an order the live
  engine rejected is in it like any other — and skipping the caps on replay rested
  live-rejected orders on the recovered book. The corollary is that neither the
  configuration nor the build may change across a recovery unless
  `matching.SemanticsVersion` says the change is safe; see
  [SEMANTICS-VERSION.md](SEMANTICS-VERSION.md). The genuinely time-dependent
  controls — `MinRestingTime` and the band-breach pause — *are* bypassed on replay,
  because re-evaluating them against replay-time timestamps would refuse commands
  the live engine accepted.
- The size and notional caps measure **what the client submitted**, which for an
  iceberg is `DisplayQty + hidden reserve` and **not** its displayed slice. Size a
  cap for the order you mean to bound, not for the part of it you will see on the
  book. Before `matching.SemanticsVersion` 3 they measured the slice, which made
  the fat-finger cap client-selectable — a venue capped at 5 lots accepted 9 shown
  3, and refused 90 shown 3 as dust. See
  [ICEBERG-ADMISSION.md](ICEBERG-ADMISSION.md).

The controls:

- **Per-order caps** (`MaxOrderQty`, `MaxOrderNotional`) and **dust floors**
  (`MinOrderQty`, `MinOrderNotional`) — bound a *single* order from both ends,
  complementing `Guardrail` (which bounds *aggregate* output). An order whose
  `price×qty` overflows int64 is always rejected — no knob disables that one and
  `Privileged` does not bypass it — and the guardrail's windowed notional
  accumulates with a saturating add so no wrap can hide a runaway. All five measure
  the client's total, per the note above. An iceberg's *refills* are not re-admitted:
  admission judges the command, and a refill is not a command, so a 1-lot tail slice
  of an order admitted at 90 rests even under a dust floor of 5.
- **Per-account cap** (`MaxOrdersPerAccount`) — bounds how many resting orders one
  user holds, against a dust/quote-stuffing flood. The count is maintained O(1) in
  the order book, so it tracks fills and rebuilds on snapshot restore.
- **Idempotency dedup** (`DedupClientOrderIDs`) — rejects a duplicate
  `(UserID, ClientOrderID)` within a bounded recent window; the key is recorded
  only on acceptance, so a rejected order stays resubmittable. This one runs on
  replay too, and has to: the guard is recovered state, not a live-only
  convenience, or a client resending across a venue restart — exactly when resends
  are most likely — double-books. *(The row above said "bypassed on replay" until
  2026-08-19. It was measured false — a duplicate is rejected identically with
  `SetReplaying(true)` — and it had always contradicted `recordClientOrderID`'s own
  doc comment. Pre-existing, corrected while this section was being rewritten.)*
- **Minimum resting time** (`MinRestingTime`) — defeats the post-size-then-pull
  spoofing pattern by refusing a too-soon cancel.
- **Mark guards** (`MaxMarkStep`, `MinMarkDepth`/`MarkDepthBand`) — `SetMarkPrice`
  returns an error and rejects an outsized single jump (`MaxMarkStep`) *and* a move
  to a price the resting book does not back with real depth (`MinMarkDepth`), so a
  thin-book oracle pump cannot lead the mark, whether in one jump or a patient
  in-step drag.
- **Iceberg peak jitter** (`IcebergPeakJitter`) — varies each hidden-reserve reload
  size deterministically, so a watcher cannot fingerprint an iceberg by its fixed
  reload.
- **Force-trade cap** (`MaxForceTradeQty`) — bounds a single liquidation/ADL
  print, forcing incremental liquidation instead of one book-clearing sweep.
- **Band-breach pause** (`BandBreachPause`) — escalates a band breach into a timed
  `Halted` pause that auto-resumes on the injected clock (LULD-style), emitting
  `HALTED`/`RESUMED` on the event stream. Guardrail trips emit `HALTED` too.

These live-ingress checks (the time-based ones and the caps/dedup) are **bypassed
during deterministic replay** — the engine has a replay mode that `pkg/wal`
`Restore` wraps recovery in, so an already-accepted cancel is never re-litigated
against replay-time timestamps and the recovered book stays byte-identical.

**Beyond the core**, companion packages address the same threat catalogue:
`auction.AuctionSession` (a call auction for open/close/halt-recovery with a
replay-safe `RandomizedClose` that defeats marking-the-close); the
`pkg/surveillance` detectors (`OTRDetector`, `CloseMarkingDetector`,
`RampingDetector`, `PingingDetector`, and `CrossBookMonitor` alongside the spoof
and rate detectors); and `pkg/gateway` (an *enforcing* token-bucket `RateGate`, a
taker speed bump, plus a CAT-style audit export in `examples/gateway`) — the
controls that correctly live in the layer above a neutral, deterministic matcher.

### Self-trade prevention (STP)

STP keys on the order's `UserID`. When an incoming order would match a resting
order from the same user:

| Mode | Constant | Behavior | ~Venue analogue |
|------|----------|----------|-----------------|
| Cancel newest | `STPCancelNewest` | Cancel the *incoming* order's remainder (default) | Binance `EXPIRE_TAKER` |
| Cancel oldest | `STPCancelOldest` | Cancel the *resting* maker, keep matching | Binance `EXPIRE_MAKER` |
| Cancel both | `STPCancelBoth` | Cancel incoming **and** the resting maker | Binance `EXPIRE_BOTH` |
| Allow | `STPAllow` | Permit the self-trade (flagged via `Trade.IsSelfTrade()`) | `NONE` |

In **pro-rata** mode, self orders are skipped rather than STP-cancelled.

### Matching priority

- **FIFO (default):** strict price then time (arrival) priority — the incoming
  order fills the oldest resting order at the best price first.
- **Pro-rata (`ProRata: true`):** at each price level, fills are split across
  resting orders in proportion to their size, with any integer remainder
  distributed so the allocation sums exactly to the traded quantity.

### Price band

A symmetric static collar around the last trade price. `0` disables it (the
default); it also has no effect until the first trade sets a reference. It is
evaluated in the cold reject path only, so it never touches the integer hot path.

---

## `matching.RunnerConfig` — concurrency

Passed to `matching.NewRunner(cfg)`. Use a `Runner` when many goroutines submit
concurrently; the bare `Engine` is single-writer (drive it from one goroutine).

| Field | Type | Purpose | Default |
|-------|------|---------|---------|
| `Engine` | `matching.Config` | The wrapped engine's config | — |
| `QueueSize` | `int` | Command-queue buffer capacity | `0` → `1024` |

Size the queue to cover your worst-case burst × drain latency. See
[INTEGRATION.md → backpressure](INTEGRATION.md#backpressure--queue-sizing).

---

## The Go runtime

Two settings outside this library move its latency. Neither is set for you: an embedded
library does not own its process.

**`GOGC`, the collector's target, is worth setting.** The engine keeps few live objects
and the caller allocates an order per command, so at the default of 100 the collector
runs dozens of times a second over a heap of some 20 MB. Raising it spends memory to run
it less often. `cmd/obsustain` at 20,000 resting orders, 50 seconds a setting, two
rounds, in ns:

| `GOGC` | p50 | p99 | p99.9 | p99.99 |
|---:|---:|---:|---:|---:|
| 100 (default) | 228, 248 | 560, 592 | 5,120, 5,376 | 16,384, 17,408 |
| 200 | 240, 240 | 512, 528 | 4,736, 4,736 | 12,544, 12,544 |
| 400 | 240, 240 | 496, 504 | 4,032, 3,968 | 10,496, 10,496 |
| **800** | 240, 240 | 496, 488 | **976, 1,024** | 10,496, 10,240 |
| 1600 | 240, 240 | 504, 480 | 896, 880 | 10,752, 10,240 |

- **800 cuts p99.9 about fivefold**, and more buys little.
- **The heap grows to about `1 + GOGC/100` times the live data**, so 800 means up to
  nine times. Set `GOMEMLIMIT` beside it, below the container's limit.
- **The worst case does not improve.** It stayed at about 3 ms throughout, on a shared
  machine whose own pauses are in that figure.
- **With one core the gain is at p99 too**: 2,048 to 512 ns with the process pinned to
  one, where the collector has nowhere else to run (one 20-second run a setting, on a
  different machine from the table).

**Transparent huge pages** (`/sys/kernel/mm/transparent_hugepage/enabled`) at `always`
instead of `madvise` took the median from about 240 to 220-228 ns in the same runs and
left the tail alone. They matter far more to a process that has just started
([`CROSS-ENGINE.md`](CROSS-ENGINE.md) §13).

The table is the bare engine on an AMD EPYC 7763 runner
([53116656904](https://github.com/intrepidkarthi/orderbook/actions/runs/53116656904)).
**They are not the gateway's figures.** Behind `cmd/obgw` a command also waits in a
queue and for the log, whose `fsync` is milliseconds
([`BENCHMARKS.md`](BENCHMARKS.md)), and nobody has measured `GOGC` there. Measure your
own:

```sh
go build -o obsustain ./cmd/obsustain
GOGC=800 ./obsustain -duration 10m -interval 1m
```

## Order-level options

Set per order (via `types.NewOrder` / `Instrument.NewOrder` and helpers):

| Option | Type | Values | Meaning |
|--------|------|--------|---------|
| `Type` | `OrderType` | `OrderTypeLimit`, `OrderTypeMarket` | rest at a price, or take immediately |
| `Side` | `Side` | `SideBuy`, `SideSell` | direction |
| `TimeInForce` | `TimeInForce` | `TIFGoodTillCancel`, `TIFImmediateOrCancel`, `TIFFillOrKill` | how long it lives (below) |
| `PostOnly` | `bool` | `o.AsPostOnly()` | reject if it would take (maker-only) |
| `ClientOrderID` | `string` | any | optional caller correlation id (for idempotency/dedup in your gateway) |

### Time-in-force

| TIF | Constant | Behavior |
|-----|----------|----------|
| Good-till-cancel | `TIFGoodTillCancel` | rest until filled or cancelled |
| Immediate-or-cancel | `TIFImmediateOrCancel` | fill what's available now, cancel the rest (never rests) |
| Fill-or-kill | `TIFFillOrKill` | fill the **entire** order atomically or reject it (no partial, book unchanged) |

---

## Order types (the real-world surface)

All constructed in `types`, submitted via the matching-`Process*` methods:

| Type | Constructor | Submit with |
|------|-------------|-------------|
| Limit / Market | `NewOrder(...)` | `Process` / `Match` |
| Stop / stop-limit | `NewStopOrder(order, stopPriceTicks)` | `ProcessStop` |
| Iceberg | `NewIcebergOrder(order, displayLots)` | `ProcessIceberg` |
| Post-only | `order.AsPostOnly()` | `Process` |
| Pegged | `NewPeggedOrder(order, ref, offsetTicks)` — `ref` ∈ `PegToBid/PegToAsk/PegToMid` | `ProcessPegged` |
| OCO / bracket | `NewOCOOrder(primary, stop)` | `ProcessOCO` |
| Trailing stop | `NewTrailingStop(order, trailTicks)` | `ProcessTrailingStop` |

See [SPEC.md §5](SPEC.md#5-the-order-model-real-world-surface) for semantics.

---

## Validation & errors

Construction and matching raise typed sentinel errors (use `errors.Is`):

`ErrInvalidPrice`, `ErrInvalidQuantity`, `ErrInvalidSide`, `ErrInvalidOrderType`,
`ErrInvalidTimeInForce`, `ErrInvalidStopPrice`, `ErrInvalidDisplayQuantity`,
`ErrInvalidPegReference`, `ErrOrderBookFull`, `ErrOrderNotFound`,
`ErrOrderNotActive`, `ErrMarketOrderNoLiquidity`, `ErrFOKCannotFill`,
`ErrPostOnlyWouldCross`, `ErrTradingHalted`, `ErrPriceOutsideBand`,
`ErrPegReferenceUnavailable`.

Rules enforced by the core: quantity > 0; limit price > 0 (market price forced to
0); side/type/TIF must be valid; stop/trail/display-qty positive; a full book
rejects new inserts.

---

## What the core deliberately does **not** configure

These belong to the gateway/risk/session layers above the engine — keep them
there. Documenting the boundary is itself the point.

| Concern | Why it's out of core | Where it goes |
|---------|----------------------|---------------|
| **Fees / rebates** | post-trade pricing, not matching | settlement layer (core emits maker/taker + fill price) |
| **Credit / margin / buying power** | account state, per-venue | pre-trade risk in the gateway |
| **Max order rate / message limits** | connection-level throttling | gateway |
| **Max position / notional caps** | account exposure | pre-trade risk |
| **Authentication / sessions** | connection concern | gateway |
| **Persistence backend & replication** | I/O must stay off the hot path | a downstream journaler stage (the core produces the event stream) |
| **Auction/session orchestration** | venue schedule | a session controller driving the engine |

### On the roadmap (production knobs not yet modeled)

Tracked for future config additions (see the repo roadmap): per-instrument
min/max order size and min-notional validation; `GTD`/`DAY` TIF with expiry; a
`DECREMENT` STP mode and cross-account `tradeGroupId`; an instrument
status/halt enum (`open`/`halt`/`cancel_only`/`post_only`/`reduce_only`); a
dynamic/asymmetric price band and a market-order slippage collar; and richer
pro-rata parameters (top-order %, minimum allocation). File an issue if you need
one prioritized.
