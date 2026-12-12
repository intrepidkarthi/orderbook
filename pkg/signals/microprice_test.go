package signals

import (
	"math"
	"testing"

	"github.com/intrepidkarthi/orderbook/pkg/orderbook"
)

func TestMicroPrice_HandWorked(t *testing.T) {
	cases := []struct {
		name string
		bids [][2]int64
		asks [][2]int64
		want float64
	}{
		{
			// Equal size: (100·5 + 101·5)/10 = 100.5, the plain mid.
			name: "balanced sizes give the mid",
			bids: [][2]int64{{100, 5}},
			asks: [][2]int64{{101, 5}},
			want: 100.5,
		},
		{
			// One lot on the ask against nine on the bid: 100 + 1·9/10.
			name: "thin ask pulls toward the ask",
			bids: [][2]int64{{100, 9}},
			asks: [][2]int64{{101, 1}},
			want: 100.9,
		},
		{
			// The mirror: one lot on the bid against nine on the ask.
			name: "thin bid pulls toward the bid",
			bids: [][2]int64{{100, 1}},
			asks: [][2]int64{{101, 9}},
			want: 100.1,
		},
		{
			// Straight from the definition: (99·3 + 103·2)/5 = 503/5.
			name: "uneven sizes match the definition",
			bids: [][2]int64{{99, 2}},
			asks: [][2]int64{{103, 3}},
			want: 100.6,
		},
		{
			// 100 + 1·2/3, a position no tick can represent.
			name: "sub-tick position survives",
			bids: [][2]int64{{100, 2}},
			asks: [][2]int64{{101, 1}},
			want: 100.0 + 2.0/3.0,
		},
		{
			// Wide spread, one lot on the ask: 98 + 4·3/4.
			name: "wide spread",
			bids: [][2]int64{{98, 3}},
			asks: [][2]int64{{102, 1}},
			want: 101,
		},
		{
			// Locked book: both sides at 100, so every weighting gives 100.
			name: "locked book",
			bids: [][2]int64{{100, 3}},
			asks: [][2]int64{{100, 7}},
			want: 100,
		},
		{
			// Crossed book: 101 + (100−101)·1/2.
			name: "crossed book",
			bids: [][2]int64{{101, 1}},
			asks: [][2]int64{{100, 1}},
			want: 100.5,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := MicroPrice(snap(tc.bids, tc.asks))
			if !ok {
				t.Fatalf("MicroPrice reported no two-sided quote, want a value")
			}
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("MicroPrice = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMicroPrice_UsesTopLevelOnly(t *testing.T) {
	// Deeper levels must not move the estimate: only the touch is weighted.
	top := snap([][2]int64{{100, 1}}, [][2]int64{{101, 3}})
	deep := snap(
		[][2]int64{{100, 1}, {99, 500}},
		[][2]int64{{101, 3}, {102, 500}},
	)
	want, _ := MicroPrice(top)
	got, ok := MicroPrice(deep)
	if !ok {
		t.Fatalf("MicroPrice on a deep book reported no quote")
	}
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("deeper levels changed the micro-price: %v, want %v", got, want)
	}
}

func TestMicroPrice_LeansAwayFromTheMid(t *testing.T) {
	// Same quote, opposite size skew: the estimate must sit on the thin side of
	// the mid, and on opposite sides for the two books.
	mid := 100.5
	thinAsk, ok := MicroPrice(snap([][2]int64{{100, 9}}, [][2]int64{{101, 1}}))
	if !ok || thinAsk <= mid {
		t.Errorf("thin-ask micro-price = %v, want > mid %v", thinAsk, mid)
	}
	thinBid, ok := MicroPrice(snap([][2]int64{{100, 1}}, [][2]int64{{101, 9}}))
	if !ok || thinBid >= mid {
		t.Errorf("thin-bid micro-price = %v, want < mid %v", thinBid, mid)
	}
	if math.Abs((thinAsk-mid)-(mid-thinBid)) > 1e-9 {
		t.Errorf("skew is not symmetric: %v and %v", thinAsk, thinBid)
	}
}

func TestMicroPrice_NoTwoSidedQuote(t *testing.T) {
	cases := []struct {
		name string
		snap func() *orderbook.Snapshot
	}{
		{"nil snapshot", func() *orderbook.Snapshot { return nil }},
		{"no bids", func() *orderbook.Snapshot { return snap(nil, [][2]int64{{101, 5}}) }},
		{"no asks", func() *orderbook.Snapshot { return snap([][2]int64{{100, 5}}, nil) }},
		{"empty book", func() *orderbook.Snapshot { return snap(nil, nil) }},
		{"zero bid size", func() *orderbook.Snapshot { return snap([][2]int64{{100, 0}}, [][2]int64{{101, 5}}) }},
		{"zero ask size", func() *orderbook.Snapshot { return snap([][2]int64{{100, 5}}, [][2]int64{{101, 0}}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := MicroPrice(tc.snap()); ok {
				t.Errorf("MicroPrice = %v, want no value", got)
			}
		})
	}
}
