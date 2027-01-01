package matching

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"github.com/intrepidkarthi/orderbook/internal/tape"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// docs/PINNED-DEFECTS.md §14: a refused fill-or-kill must not move anybody's place in
// the queue, and above all not its sender's.

// TestRejectedFOKDoesNotJumpItsSenderUpTheQueue is issue #31 as it was reported. Alice
// and Bob rest at one price, Alice first. Bob sends a fill-or-kill that trades with
// Alice, meets his own order and is refused. The next buyer must still get Alice.
func TestRejectedFOKDoesNotJumpItsSenderUpTheQueue(t *testing.T) {
	for _, side := range []types.Side{types.SideSell, types.SideBuy} {
		t.Run(string(side)+" makers", func(t *testing.T) {
			e := NewEngine(DefaultConfig("Q"))
			opp := types.SideBuy
			if side == types.SideBuy {
				opp = types.SideSell
			}
			send := func(user string, s types.Side, qty int64, tif types.TimeInForce) *MatchResult {
				t.Helper()
				o, err := types.NewOrder(user, "Q", s, types.OrderTypeLimit, 100, qty, tif)
				if err != nil {
					t.Fatalf("NewOrder: %v", err)
				}
				return e.Process(o)
			}
			alice := send("alice", side, 5, types.TIFGoodTillCancel).Order
			bob := send("bob", side, 5, types.TIFGoodTillCancel).Order
			if res := send("bob", opp, 10, types.TIFFillOrKill); res.Status != types.OrderStatusRejected {
				t.Fatalf("bob's fill-or-kill is %s, want REJECTED", res.Status)
			}
			if got, want := levelIDs(e, side, 100), []int64{alice.ID, bob.ID}; !slices.Equal(got, want) {
				t.Errorf("the level reads %v after the refusal, want %v", got, want)
			}
			res := send("carol", opp, 5, types.TIFGoodTillCancel)
			if len(res.Trades) != 1 || res.Trades[0].MakerOrderID != alice.ID {
				t.Errorf("carol traded %+v, want one fill against alice's order %d", res.Trades, alice.ID)
			}
			checkInvariants(t, e, nil)
		})
	}
}

// TestRejectedFOKKeepsTheQueueUnderSelfTradePrevention is the generated half, over what
// TestRejectedFOKPreservesEveryLevelsQueueOrder leaves out: accounts that meet
// themselves, every self-trade mode, both allocation policies, and icebergs among them.
//
// A refusal may still take the sender's OWN orders off the book, because that is what
// its mode asked for. So the property is: nobody else's order leaves a level, and what
// remains is in the order it was in.
func TestRejectedFOKKeepsTheQueueUnderSelfTradePrevention(t *testing.T) {
	modes := []SelfTradePrevention{STPCancelNewest, STPCancelOldest, STPCancelBoth, STPDecrement, STPAllow}
	for _, proRata := range []bool{false, true} {
		for _, mode := range modes {
			t.Run(fmt.Sprintf("prorata=%t/%s", proRata, mode), func(t *testing.T) {
				refusedAfterTrading := 0
				for seed := int64(1); seed <= 60; seed++ {
					rng := rand.New(rand.NewSource(seed))
					cfg := DefaultConfig("QS")
					cfg.ProRata, cfg.SelfTradePrevention = proRata, mode
					e := NewEngine(cfg)
					for step := range 60 {
						user := fmt.Sprintf("u%d", rng.Intn(4))
						price := int64(99 + rng.Intn(3))
						qty := int64(1 + rng.Intn(9))
						side := types.SideSell
						if rng.Intn(5) == 0 {
							side = types.SideBuy
						}
						kind := rng.Intn(4)
						tif := types.TIFGoodTillCancel
						if kind == 3 {
							side, tif, qty = types.SideBuy, types.TIFFillOrKill, qty*5
						}
						total := qty
						if kind == 0 {
							total += int64(1 + rng.Intn(12))
						}
						o, err := types.NewOrder(user, "QS", side, types.OrderTypeLimit, price, total, tif)
						if err != nil {
							t.Fatalf("NewOrder: %v", err)
						}
						if kind == 0 {
							ib, err := types.NewIcebergOrder(o, qty)
							if err != nil {
								t.Fatalf("NewIcebergOrder: %v", err)
							}
							e.ProcessIceberg(ib)
							continue
						}
						if kind != 3 {
							e.Process(o)
							continue
						}

						before := map[int64][]*types.Order{}
						owner := map[int64]string{}
						for p := int64(99); p <= 101; p++ {
							before[p] = e.Book().GetOrdersAtPrice(types.SideSell, p)
							for _, r := range before[p] {
								owner[r.ID] = r.UserID
							}
						}
						res := e.Process(o)
						if res.Status != types.OrderStatusRejected {
							continue
						}
						if o.FilledQty > 0 {
							refusedAfterTrading++
						}
						for p := int64(99); p <= 101; p++ {
							got := levelIDs(e, types.SideSell, p)
							var want []int64
							for _, r := range before[p] {
								if slices.Contains(got, r.ID) {
									want = append(want, r.ID)
								} else if owner[r.ID] != user {
									t.Fatalf("seed %d, command %d: %s's refused fill-or-kill took %s's order %d off level %d",
										seed, step, user, owner[r.ID], r.ID, p)
								}
							}
							if !slices.Equal(got, want) {
								t.Fatalf("seed %d, command %d: %s's refused fill-or-kill rewrote level %d to %v, want %v",
									seed, step, user, p, got, want)
							}
						}
						checkInvariants(t, e, nil)
					}
				}
				if refusedAfterTrading == 0 {
					t.Fatal("no fill-or-kill was refused after trading, so nothing was tested")
				}
			})
		}
	}
}

// TestDifferentialRefusedFOKs drives the engine and the reference matcher through tapes
// crowded enough to refuse a fill-or-kill partway down a shared level. The general
// tapes never do: with the model corrected and the engine not, TestDifferentialTape
// stayed green.
func TestDifferentialRefusedFOKs(t *testing.T) {
	for _, p := range diffProfiles() {
		if p.engine().MaxOrders < 100 {
			continue // the capped profile refuses most of these at intake
		}
		for seed := uint64(1); seed <= 20; seed++ {
			t.Run(fmt.Sprintf("%s/seed=%d", p.name, seed), func(t *testing.T) {
				rng := rand.New(rand.NewSource(int64(seed)))
				cmds := make([]tape.Cmd, 80)
				for i := range cmds {
					c := tape.Cmd{
						Pos: i, Kind: tape.Submit,
						User: fmt.Sprintf("u%d", rng.Intn(4)), Sell: rng.Intn(5) != 0,
						Price: int64(99 + rng.Intn(3)), Qty: int64(1 + rng.Intn(9)),
					}
					if rng.Intn(4) == 0 {
						c.Sell, c.TIF, c.Qty, c.STP = false, 2, c.Qty*5, uint8(rng.Intn(6))
					}
					cmds[i] = c
				}
				if f := runDiff(p, cmds, true, t); f != nil {
					report(t, p, seed, cmds, f)
				}
			})
		}
	}
}
