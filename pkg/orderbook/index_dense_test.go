package orderbook

import (
	"math/rand"
	"reflect"
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/types"
)

// The dense index mode (docs/BOOK-INDEX.md §5) changes where an entry lives, never
// what the index answers. These tests hold both modes to a plain map, and two whole
// books to each other, under id patterns that suit each mode and patterns that suit
// neither: a wrong setting may be slower, and must never be incorrect.

// idPatterns are the shapes of id a book can be handed.
func idPatterns(n int) map[string][]int64 {
	rng := rand.New(rand.NewSource(0x1D5))
	dense := make([]int64, n)
	sparse := make([]int64, n)
	strided := make([]int64, n)
	sharded := make([]int64, n)
	next := int64(1_000_000)
	for i := range n {
		dense[i] = int64(i + 1)
		next += 1 + rng.Int63n(9000) // an exchange-wide counter, seen by one book
		sparse[i] = next
		strided[i] = int64(i+1) << 12 // every id shares its low twelve bits
		sharded[i] = 7<<48 | int64(i+1)
	}
	return map[string][]int64{"dense": dense, "sparse": sparse, "strided": strided, "sharded": sharded}
}

func TestOrderIndexModesAgreeWithAMap(t *testing.T) {
	const n = 5000
	for name, ids := range idPatterns(n) {
		for _, dense := range []bool{false, true} {
			oi := newOrderIndex(8, dense) // tiny, so it grows many times
			want := map[int64]*node{}
			nodes := make([]node, n)
			rng := rand.New(rand.NewSource(int64(len(name))))
			for i, id := range ids {
				oi.put(id, &nodes[i])
				want[id] = &nodes[i]
				if i%3 == 2 { // churn: delete an earlier id
					victim := ids[rng.Intn(i)]
					if got := oi.del(victim); got != (want[victim] != nil) {
						t.Fatalf("%s dense=%v: del(%d) = %v, map says present=%v", name, dense, victim, got, want[victim] != nil)
					}
					delete(want, victim)
				}
			}
			if oi.len() != len(want) {
				t.Errorf("%s dense=%v: len %d, want %d", name, dense, oi.len(), len(want))
			}
			for _, id := range ids {
				got, ok := oi.get(id)
				if w, present := want[id]; ok != present || got != w {
					t.Errorf("%s dense=%v: get(%d) = %p,%v; want %p,%v", name, dense, id, got, ok, w, present)
				}
			}
		}
	}
}

func TestDenseAndHashedBooksBuildTheSameBook(t *testing.T) {
	const n = 4000
	for name, ids := range idPatterns(n) {
		books := [2]*OrderBook{
			New(Config{Symbol: "X", MaxOrders: 2 * n}),
			New(Config{Symbol: "X", MaxOrders: 2 * n, DenseIDs: true}),
		}
		rng := rand.New(rand.NewSource(0xB00C))
		for i, id := range ids {
			side, price := types.SideBuy, int64(900+rng.Intn(100))
			if rng.Intn(2) == 0 {
				side, price = types.SideSell, int64(1001+rng.Intn(100))
			}
			victim := int64(0)
			if i > 0 && i%4 == 0 {
				victim = ids[rng.Intn(i)]
			}
			for _, b := range books {
				o, err := types.NewOrder("u", "X", side, types.OrderTypeLimit, price, 5, types.TIFGoodTillCancel)
				if err != nil {
					t.Fatal(err)
				}
				o.ID = id
				if err := b.Add(o); err != nil {
					t.Fatalf("%s: Add(%d): %v", name, id, err)
				}
				if victim != 0 {
					_, _ = b.Remove(victim)
				}
			}
		}
		hashed, dense := books[0].SnapshotL3(1000), books[1].SnapshotL3(1000)
		hashed.Timestamp = dense.Timestamp
		if len(hashed.Bids) == 0 || len(hashed.Asks) == 0 {
			t.Fatalf("%s ids: the snapshot is empty, so the comparison would prove nothing", name)
		}
		if !reflect.DeepEqual(hashed, dense) {
			t.Errorf("%s ids: the dense-index book differs from the hashed one", name)
		}
		if books[0].Count() != books[1].Count() {
			t.Errorf("%s ids: %d resting against %d", name, books[0].Count(), books[1].Count())
		}
	}
}
