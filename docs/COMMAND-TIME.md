# Command Time — The Instant a Command Was Decided At, Kept in the Log

Status: **implemented** — written as a spec before any code; §9 records what building it
found · Author: Karthikeyan NG · Last updated: 2026-12-22

Companion documents:
- [`JOURNAL-COMPLETENESS.md`](JOURNAL-COMPLETENESS.md) — every mutating command is in
  the log. This spec finds that "every command" was the right test, but "the command"
  was the wrong unit: a command's outcome also depends on *when* it ran, and that is
  not in the log.
- [`SEMANTICS-VERSION.md`](SEMANTICS-VERSION.md) — how a change to what the engine
  decides is gated. §6 says when this spec needs a bump.
- [`REPLICATION.md`](REPLICATION.md) — a follower applies the same records, so it
  inherits every fix and every defect here.

---

## 1. Why this exists

Market-maker protection needs a window in time: "more than N lots filled in M
milliseconds, pull everything". Mapping the code for that design found that the
engine cannot replay a decision that depends on time, and that two features which
already ship depend on time.

The WAL records a command's intent (the order, the cancel id, the user) and nothing
about when it ran. On replay the engine reads its clock again, at replay time, and
decides again. Every decision that compares against "now" can come out differently.
Three were measured on 2026-12-22, each with a throwaway test against `main`
(`8b1df53`..`28838d7`):

**1. A GTD order that traded, replayed after its deadline, loses its trade.**
A GTD sell for 10 at 100, deadline 09:30. A buy for 4 at 100 trades against it. A bid
for 5 at 99 rests. The venue restarts at 11:00 and replays the log.

| | trades | best bid |
|---|---|---|
| live | 1 | 99 × 5 |
| recovered | **0** | **100 × 4** |

On replay `resolveExpiry` compares the deadline against the replay clock, refuses the
sell as already expired, and the buy that traded against it rests instead. A print the
market saw is gone, and the recovered book is one no participant ever saw. This is the
property the project exists to keep.

**2. GTD and DAY orders restored from a snapshot never expire.** `e.expiries`, the
deadline heap, is not in `EngineSnapshot`. A restored engine has
`PendingExpiries() == 0` while the order rests; an hour past its deadline it is still
in the book. `cmd/obgw` checkpoints, so this reaches the shipped gateway.

**3. A DAY order's deadline is not in its record.** `logCommand` marshals the order
before `Match` calls `resolveExpiry`, which is where a DAY order gets its deadline from
`Config.SessionClose`. Replay asks `SessionClose` again, at replay time. An embedder
whose `SessionClose` returns "today's close" brings yesterday's DAY orders back alive
with today's deadline. `cmd/obgw` never sets `SessionClose`, so it refuses DAY orders
and only library embedders are exposed.

There is a fourth, smaller and not a time defect, found by the same mapping:
`CancelAllForUser` ranges over the `trailingStops` map, so the order of the cancels it
emits for trailing stops is random. The digest is unaffected; the event stream is not
reproducible.

## 2. What is decided here

1. Every record carries the instant its command was decided at.
2. Live and replay read time the same way: the runner pins one instant per command,
   and every clock read inside that command returns it. Replay pins the recorded one.
3. Every journalled command expires due orders first, so expiry is a function of the
   recorded instants, not of when an unjournalled ticker happened to fire.
4. A DAY order's resolved deadline is in its record.
5. The snapshot carries enough to rebuild the deadline heap.
6. `CancelAllForUser` cancels trailing stops in id order.

And what is not: removing the replay bypasses for `MinRestingTime` and the band-breach
pause (§8), any change to the wire, and market-maker protection itself, which comes
after this and builds on it.

## 3. The defect, stated as one sentence

> A record names what was asked; the outcome also depends on when it was asked; the
> log keeps the first and the engine re-reads the second.

`Digest()` already knows this. It normalises order timestamps, `PausedUntil`, the
guardrail's window start and a bust's time away (`snapshot.go` §`Digest`), because
"a replayed order is stamped with the clock at replay time". That was treated as a
property of timestamps — cosmetic, normalise them out. Defect 1 shows it is a property
of *decisions*: a comparison against the clock is a decision, and a different clock
decides differently.

## 4. The design

### 4.1 One instant per command, pinned

Today the engine reads `Config.Clock` at a dozen sites: once per order in `nextID`,
lazily in `commandNow`, and directly in `Cancel`, `CancelAllForUser`, `Reduce`,
`ExpireDue`, `Bust`, `Uncross`, `maybeAutoResume` and the band-breach pause.

All of them go through one method:

```go
// instant is the time this command is decided at. Under a Runner it is pinned for
// the whole command, and the record carries it; on replay the record's instant is
// pinned instead. Called directly on an Engine, it is the clock.
func (e *Engine) instant() time.Time
```

and the engine gains one exported method, for the log package to pin an instant on
replay:

```go
// SetInstant pins the time every clock read returns until it is cleared with the
// zero time. A Runner pins one per command; wal.Restore pins each record's.
func (e *Engine) SetInstant(t time.Time)
```

The Runner reads the clock once per command in `dispatch`, before `logCommand`, pins
it, logs it, applies the command, and unpins. Live and replay then run one code path
against one instant. The existing "read once per order" cache in `nextID` becomes "read
once per command", which removes a clock read from paths that read twice today
(`Cancel` reads at :2557 and again at :2560).

### 4.2 The record carries it

`wal.Entry` gains one field:

```go
At int64 `json:"at,omitempty"` // the command's instant, Unix nanoseconds UTC; 0 in records written before COMMAND-TIME
```

An integer, not a `time.Time`: `omitempty` does not omit a zero struct, and a record
written before this change must decode to `At == 0`, which replay reads as "no instant
recorded, use the clock" — exactly today's behaviour, so an old log replays as it does
now and no worse.

### 4.3 How the instant reaches the record

Every `CommandLog` method gains a first parameter, `at time.Time`. This breaks every
implementer (`wal.Writer`, `cmd/obgw`'s `synclog` and `timedlog`, the test logs), on
purpose, for the reason the interface's own comment gives for `AppendSetPhase`: an
optional `TimedLog` that `logCommand` type-asserts would let an implementer drop the
instant by omission, and the defect this fixes would come back as the mechanism of its
own fix. Durability an implementer can decline by omission is not a guarantee.

### 4.4 Expiry at the top of every journalled command

`expireDue` runs at the top of `Match` and `Cancel` today, and of nothing else.
Between commands, `cmd/obgw` expires on a ticker through `Runner.ExpireDue`, which is
classified read-only and not journalled — correctly, *if* its effects are reproduced
by the next journalled command. They are not when that command is a `Reduce`, a
`CancelAll`, a stop, or a control command, none of which expire first: live, the ticker expired the order
and `Reduce` refuses it; replayed, nothing expired it and `Reduce` shrinks it.

So every mutating entry point expires due orders first, at its pinned instant. The
ticker stays unjournalled and becomes what its comment says it is: a way to make
market data see expiry sooner, never a decision replay has to reproduce.

### 4.5 A DAY order's deadline in its record

For a DAY order the runner resolves the deadline from `SessionClose` before logging,
so the record's `Order.ExpiresAt` carries it. `resolveExpiry` keeps a deadline that is
already set when the engine is replaying; live, it resolves from `SessionClose` as
today, at the same pinned instant, so the two agree. A DAY order submitted directly to
an `Engine` with `ExpiresAt` already set still has it overwritten, as today.

### 4.6 The snapshot rebuilds the deadline heap

Restored resting orders already carry `ExpiresAt`. `LoadSnapshot` pushes a heap entry
for every restored order whose time-in-force is DAY or GTD. No snapshot field is added,
so old snapshots restore with their deadlines too.

### 4.7 Trailing stops cancelled in id order

`CancelAllForUser` collects the account's trailing-stop ids, sorts them, then cancels.

## 5. Deliverables, in order

Each step is a commit; each test is watched failing before its fix lands, and the
failure is recorded in §9.

1. **Pin the defects.** Tests that fail on `main`:
   - `TestGTDTradeSurvivesReplayAfterItsDeadline` (pkg/wal) — defect 1, the table above.
   - `TestRestoredOrdersStillExpire` (pkg/matching) — defect 2.
   - `TestDayDeadlineReplaysFromTheRecord` (pkg/wal) — defect 3, with a `SessionClose`
     that moves between the live run and the replay.
   - `TestReduceAfterAnUnloggedExpiryReplays` (pkg/wal) — §4.4.
   - `TestCancelAllOrdersTrailingStopsById` (pkg/matching) — defect 4.
2. **Snapshot rebuilds the heap** (§4.6). Independent of the rest; lands first.
3. **Trailing stops in id order** (§4.7).
4. **`instant()` and `SetInstant`** (§4.1). Pure refactor: every clock read goes through
   one method. No test result changes; the bench gate must stay green.
5. **`Entry.At`, the `CommandLog` signature, the Runner pin, `restoreEntry`** (§4.2–4.3).
   Defect 1 passes.
6. **Expiry at the top of every journalled command** (§4.4).
7. **DAY deadline in the record** (§4.5). Defect 3 passes.
8. **Replication drill D12**: a follower that falls behind past a GTD deadline and
   catches up holds the primary's digest.
9. **Docs**: `COMPATIBILITY.md` (the `CommandLog` break), `CHANGELOG.md`
   (`Fixed` for 1–4, `Changed` for the interface), `PRODUCTION-READINESS.md`,
   `JOURNAL-COMPLETENESS.md` (a pointer here).

## 6. SemanticsVersion

Steps 2–5 and 7 change no live decision: a live engine decides exactly as before, and
replay now decides as live did. Step 6 changes one: a `Reduce`, `CancelAll`, stop or
control command arriving after an order's deadline, with no ticker in between, now
finds the order expired. That is a semantic change. Per SEMANTICS-VERSION §5.4, the
corpus is extended until it shows (an order with a deadline, a clock step past it, a
`Reduce` on it) and the version goes from 4 to 5. If the corpus cannot be made to
show it, that is a finding to record here, not a reason to skip the bump.

## 7. How this can fail, stated in advance

- **The pin leaks.** A path that reads `e.clock` directly after step 4 decides on
  wall time. Guard: step 4 makes `e.clock` unexported behind `instant()`, and a test
  greps `pkg/matching` for `e.clock(` outside `instant`.
- **The bench gate.** One clock read per command instead of per order is fewer reads,
  not more; the extra cost is ~25 bytes of JSON per record. If the WAL throughput
  benchmarks move past the gate, that is measured and recorded, not waved through.
- **Old logs.** A record with `At == 0` must replay exactly as today. A test replays a
  log written by `v0.31.0`'s format and compares digests.
- **Clock going backwards.** A pinned instant that is earlier than the previous one
  (NTP step) is recorded as it was; replay reproduces it. No monotonic clamp is added
  here, because a clamp would be a live decision change with its own semantics.

## 8. Out of scope, and why

- **The replay bypasses.** `MinRestingTime` and the band-breach pause are skipped on
  replay because replay could not know the original timing. With recorded instants it
  can, and the bypasses become unnecessary. Removing them is a separate change with its
  own risk (a record written without `At` still needs them) and is left for later.
- **The digest's timestamp normalisation.** With recorded instants, a replayed order's
  timestamps equal the live ones, and `Digest()` could stop normalising them. Left
  until the bypasses go, so that one change does not hide another.
- **Market-maker protection.** Its fill window will be measured in pinned instants and
  replay exactly because of this spec. Its own spec follows.

## 9. What building it found

*Recorded as each step lands: the measured failure of each pinning test, then what
the fix changed.*

### 9.1 The pinning tests on `main` (`a5d3d66`)

| test | on `main` |
|---|---|
| `TestRestoredOrdersStillExpire` | **fails**: the restored engine schedules 0 deadlines, want 2; the GTD order rests an hour past its deadline; 2 orders rest after every deadline |
| `TestCancelAllOrdersTrailingStopsById` | **fails**: 32 trailing stops cancelled as `[24 16 22 17 13 20 26 …]`, a different order each run |
| `TestGTDTradeSurvivesReplayAfterItsDeadline` | **fails**: recovered 0 trades, best bid 100 × 4; digests differ |
| `TestDayDeadlineReplaysFromTheRecord` | **fails**: yesterday's DAY order rests after recovery with tomorrow's deadline |
| `TestReduceAfterAnUnloggedExpiryReplays` | **passes, for the wrong reason**: replay refuses the GTD order outright (defect 1), so the `Reduce` finds nothing either way. It is expected to fail once step 5 lands and to pass again at step 6. |

Each test lands in the commit that makes it pass, so `main` stays green; the two
`pkg/wal` tests land with steps 5–7.

### 9.2 Step 2: the heap is rebuilt on restore

`LoadSnapshot` calls `trackExpiry` for every order it re-adds. Building it found one
more thing: the heap did not break ties. Every DAY order shares one deadline, so
orders with equal deadlines expired in an order that depended on the heap's insertion
history, and a heap rebuilt from a snapshot has a different history from the live one.
`expiryQueue.Less` now orders equal deadlines by order id. The semantics corpus is
unchanged by it (`internal/semcheck` passes without an update).

### 9.3 Step 3: trailing stops in id order

`CancelAllForUser` collects the account's trailing-stop ids, sorts them, and cancels
in that order. `TestCancelAllOrdersTrailingStopsById` passes; the semantics corpus does
not change.

### 9.4 Step 4: one way to read the clock

Twelve reads of `e.clock()` in `engine.go`, `bust.go` and `phase.go` now go through
`e.instant()`, which returns the pinned instant if there is one. `Engine.SetInstant` is
the one addition to the public API. `TestSetInstantPinsEveryClockRead` checks a pinned
instant decides and stamps; `TestNoClockReadBypassesInstant` counts `e.clock()` reads in
the package's source and fails on any outside `instant()`. Sabotaged with a direct read
in `bust.go`, it fails naming the file. A bust's `At` is now UTC, like every other time
the engine stamps; `Digest()` normalises it away, so no digest moves.

### 9.5 Step 5: the instant in the record

Every `CommandLog` method takes the command's instant first; `wal.Entry` carries it as
`At`, Unix nanoseconds, omitted when zero; the Runner reads the clock once per command
with `pinNow`, before the log, and unpins after; `restoreEntry` pins a record's `At`
before applying it. `commandNow` returns the pinned instant when there is one, so a
stale cached `e.now` from an earlier command cannot stand in for it.

`TestGTDTradeSurvivesReplayAfterItsDeadline` passes: the recovered engine holds the
trade and the live digest. As §9.1 predicted, `TestReduceAfterAnUnloggedExpiryReplays`
now fails, because replay accepts the GTD order and nothing expires it before the
`Reduce`; step 6 is its fix.

The `CommandLog` break reached nine implementers (`wal.Writer`, `cmd/obgw`'s
`syncingLog` and `timedLog`, six test logs) and about 125 call sites; the wrappers
forward the instant, and direct calls in tests pass the zero time, which writes a
record that replays against the clock as before. The semantics corpus does not
change: no live decision moved.

One test moved. `TestTheByteBudgetIsFlooredByMinSegments` asserted the retained bytes
exceed `MinSegments × MaxSegmentBytes`. A segment is sealed *before* the record that
would overflow it, so each sealed segment is up to one record short of full, and the
assertion had held only because the active segment covered the slack. With records
~25 bytes longer it stopped covering it (16,256 bytes against 16,384). The assertion
now states the guarantee: `MinSegments` segments each within one record of full.

### 9.6 Step 6: expiry first, in the engine, and the version moves

The first cut put the expiry in the Runner's `dispatch` and in `restoreEntry`, the two
places every journalled command passes through. It passed
`TestReduceAfterAnUnloggedExpiryReplays` and left `internal/semcheck` green, and that
was the problem: the corpus drives the `Engine`, not the Runner, so a decision changed
at the Runner is invisible to the fingerprint, Rule 22 forbids the bump, and a log
written by this build replayed by an earlier one would decide differently with nothing
to refuse it. That is the gate's whole job. So the change moved to where the semantics
live: `expireFirst` at the top of every mutating `Engine` entry point (`Reduce`,
`CancelAllForUser`, the five conditional kinds, `Halt`, `Resume`, `SetCancelOnly`,
`SetMarkPrice`, `Bust`, `SetPhase`); `Match` and `Cancel` already did. Replay goes
through the same entry points, so it needs nothing of its own.

The corpus could not see it either way, because every expiry line in it reaches a
`Match`. Seven lines were appended to `conditional`: a GTD order, three halt/resume
pairs, and a `Reduce` on the order. On `SemanticsVersion` 4 the `Reduce` shrinks an
order past its deadline; on 5 the order expires at the second `Resume` and the `Reduce`
finds nothing. No existing line moved. Sabotaged with `expireFirst` emptied, the
fingerprint shows `REDUCED` and `TestReduceAfterAnUnloggedExpiryReplays` fails.

The deadline in that case is tuned to the stepping clock: accepted from 129 ms,
expiring later as it grows. 132 ms leaves three reads of margin after the `Submit` and
expires three commands before the `Reduce`. The bench gate's two digests moved with
the version (`BENCHGATE_UPDATE=1`).

### 9.7 Step 7: a DAY order's deadline in its record

The Runner's `stampDayDeadlines` resolves every DAY order a command carries from
`SessionClose` before `logCommand`, so the record holds the deadline. Live,
`resolveExpiry` resolves it again from the same `SessionClose` and agrees; replaying,
it keeps the recorded one and checks it against the pinned instant.
`TestDayDeadlineReplaysFromTheRecord` passes; with the stamp removed it fails as on
`main`, yesterday's order resting with tomorrow's deadline. Live decisions do not
change, so the corpus does not either; the replay change ships under version 5 with
step 6.

### 9.8 Step 8: drill D12

D8 is taken, so the drill is D12 (`TestDrillD12_AFollowerOnAnotherClockAgrees`). The
spec asked for a follower that falls behind past a deadline; the sharper case turned
out to need no lag at all. A follower decides against its own clock, so a primary and
follower whose clocks merely *disagree* diverged before this slice, with every record
delivered on time. The primary runs on a fixed July morning, the follower on the real
clock; a GTD sell trades on the primary and the follower holds its digest. With the
pin removed from `restoreEntry` it diverges. Ten runs under `GOMAXPROCS=2 -cpu 1,2`
pass.

### 9.9 Step 9: old logs, and the documents

§7 promised a replay of a log in the earlier format. A record written with the zero
instant omits `at`, which is byte for byte what every earlier build wrote, so
`TestARecordWithoutAnInstantReplaysAsBefore` writes one, checks the file holds no
`"at":` and every entry decodes with `At == 0`, and replays it to the live digest. The
rest of the suite is a second witness: about seventy existing call sites now pass the
zero instant and replay exactly as they did.

`COMPATIBILITY.md` records the `CommandLog` break as the second time that rule was
paid knowingly; `PRODUCTION-READINESS.md`'s "Recovery is exact" row says what it now
covers; `JOURNAL-COMPLETENESS.md` points here; `REPLICATION.md` lists D12.

Still out of scope, as §8 says: removing the replay bypasses for `MinRestingTime` and
the band-breach pause, and the digest's timestamp normalisation. Both are now
removable, and neither is removed here.
