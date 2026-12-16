package signals

import (
	"github.com/intrepidkarthi/orderbook/pkg/orderbook"
)

// MicroPrice returns the size-weighted mid at the top of the book — Stoikov's
// micro-price:
//
//	(bid·askQty + ask·bidQty) / (bidQty + askQty)
//
// It leans toward the side that is thinner, because that is the side a trade is
// more likely to move: a one-lot ask resting under nine lots of bid pulls the
// estimate most of the way to the ask, while the plain mid stays put halfway.
// When the two sizes are equal it is exactly the mid.
//
// The result is in ticks as a float64 so that a sub-tick position survives. The
// core library keeps prices exact as int64; this is a derived estimate of where
// the next trade is likely to print, not a price an order can rest at. Round it
// to a tick with int64(math.Round(p)) where a tick is what you need.
//
// It reports false when there is no two-sided quote to weight — a nil snapshot,
// an empty side, or a side whose size is not positive — because the weighted mid
// needs weight on both sides. A locked or crossed book (bid >= ask) still
// returns a value: the arithmetic is well defined there, and refusing it would
// hide a state the caller may be looking for.
func MicroPrice(snap *orderbook.Snapshot) (float64, bool) {
	if snap == nil || len(snap.Bids) == 0 || len(snap.Asks) == 0 {
		return 0, false
	}
	bid, ask := snap.Bids[0], snap.Asks[0]
	if bid.Quantity <= 0 || ask.Quantity <= 0 {
		return 0, false
	}
	// bid + (ask-bid)·bidQty/total is the same quantity as the definition above,
	// rearranged so the result is exactly bid when the spread is zero and no
	// price·size product, which can exceed float64's 2^53, is formed.
	bidQty := float64(bid.Quantity)
	total := bidQty + float64(ask.Quantity)
	return float64(bid.Price) + (float64(ask.Price)-float64(bid.Price))*bidQty/total, true
}
