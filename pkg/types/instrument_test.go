package types

import (
	"errors"
	"math"
	"testing"

	"github.com/shopspring/decimal"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestInstrument_RoundTrip(t *testing.T) {
	inst := NewInstrument("BTC-USD", d("0.01"), d("0.001"))

	cases := []struct {
		price     string
		wantTicks int64
		qty       string
		wantLots  int64
	}{
		{"30000", 3000000, "0.5", 500},
		{"30000.01", 3000001, "0.001", 1},
		{"0.05", 5, "1", 1000},
		{"100.55", 10055, "12.345", 12345},
	}
	for _, c := range cases {
		gotTicks := inst.PriceToTicks(d(c.price))
		if gotTicks != c.wantTicks {
			t.Errorf("PriceToTicks(%s) = %d, want %d", c.price, gotTicks, c.wantTicks)
		}
		// ticks → price → ticks must be stable.
		if back := inst.PriceToTicks(inst.TicksToPrice(gotTicks)); back != gotTicks {
			t.Errorf("price round-trip lost value: %d -> %s -> %d", gotTicks, inst.TicksToPrice(gotTicks), back)
		}
		gotLots := inst.QtyToLots(d(c.qty))
		if gotLots != c.wantLots {
			t.Errorf("QtyToLots(%s) = %d, want %d", c.qty, gotLots, c.wantLots)
		}
		if back := inst.QtyToLots(inst.LotsToQty(gotLots)); back != gotLots {
			t.Errorf("qty round-trip lost value: %d -> %s -> %d", gotLots, inst.LotsToQty(gotLots), back)
		}
	}
}

func TestInstrument_TicksToPriceValue(t *testing.T) {
	inst := NewInstrument("X", d("0.01"), d("1"))
	if got := inst.TicksToPrice(10055); !got.Equal(d("100.55")) {
		t.Errorf("TicksToPrice(10055) = %s, want 100.55", got)
	}
	if got := inst.LotsToQty(3); !got.Equal(d("3")) {
		t.Errorf("LotsToQty(3) = %s, want 3", got)
	}
}

func TestInstrument_DefaultsToUnitGrid(t *testing.T) {
	// Zero tick/lot default to 1, so ticks == whole price units.
	inst := NewInstrument("X", decimal.Zero, decimal.Zero)
	if got := inst.PriceToTicks(d("42")); got != 42 {
		t.Errorf("unit-grid PriceToTicks(42) = %d, want 42", got)
	}
	if got := inst.QtyToLots(d("7")); got != 7 {
		t.Errorf("unit-grid QtyToLots(7) = %d, want 7", got)
	}
}

func TestInstrument_NewOrder(t *testing.T) {
	inst := NewInstrument("BTC-USD", d("0.01"), d("0.001"))
	o, err := inst.NewOrder("alice", SideBuy, OrderTypeLimit, d("30000.50"), d("0.25"), TIFGoodTillCancel)
	if err != nil {
		t.Fatalf("NewOrder: %v", err)
	}
	if o.Price != 3000050 {
		t.Errorf("price ticks = %d, want 3000050", o.Price)
	}
	if o.Quantity != 250 {
		t.Errorf("qty lots = %d, want 250", o.Quantity)
	}
	if o.Symbol != "BTC-USD" {
		t.Errorf("symbol = %q, want BTC-USD", o.Symbol)
	}
	// Market orders ignore the price entirely.
	m, _ := inst.NewOrder("bob", SideSell, OrderTypeMarket, d("999"), d("1"), TIFImmediateOrCancel)
	if m.Price != 0 {
		t.Errorf("market price ticks = %d, want 0", m.Price)
	}
}

// TestInstrument_NewOrderRefusesWhatItCannotRepresent: a client's price or quantity is
// taken exactly or refused. Rounding used to lift a 100.007 buy to 100.01, and a price
// past int64 ticks used to wrap and be accepted as 0.01.
func TestInstrument_NewOrderRefusesWhatItCannotRepresent(t *testing.T) {
	inst := NewInstrument("BTC-USD", d("0.01"), d("0.001"))
	cases := []struct {
		name, price, qty string
		want             error
	}{
		{"price between ticks", "100.007", "1", ErrOffGrid},
		{"price under half a tick", "0.004", "1", ErrOffGrid},
		{"price off the grid past 16 places", "100.0000000000000000000001", "1", ErrOffGrid},
		{"quantity between lots", "100", "0.0016", ErrOffGrid},
		{"price that wrapped to one tick", "184467440737095516.17", "1", ErrGridOverflow},
		{"price one tick past int64", "92233720368547758.08", "1", ErrGridOverflow},
		{"quantity past int64", "100", "9223372036854775.808", ErrGridOverflow},
		{"huge exponent", "1e999999999", "1", ErrGridOverflow},
		{"tiny exponent", "1e-999999999", "1", ErrOffGrid},
		{"zero quantity", "100", "0", ErrInvalidQuantity},
		{"negative price", "-1", "1", ErrInvalidPrice},
	}
	for _, c := range cases {
		o, err := inst.NewOrder("alice", SideBuy, OrderTypeLimit, d(c.price), d(c.qty), TIFGoodTillCancel)
		if !errors.Is(err, c.want) || o != nil {
			t.Errorf("%s: NewOrder(%s, %s) = %v, %v; want error %v", c.name, c.price, c.qty, o, err, c.want)
		}
	}
	// The largest price that fits is still exact, and trailing zeros are on the grid.
	for price, want := range map[string]int64{"92233720368547758.07": math.MaxInt64, "100.0100000": 10001, "1e2": 10000} {
		if got, err := inst.PriceToTicksExact(d(price)); err != nil || got != want {
			t.Errorf("PriceToTicksExact(%s) = %d, %v; want %d", price, got, err, want)
		}
	}
	// A market order's price is ignored, so it is not checked either.
	if _, err := inst.NewOrder("bob", SideSell, OrderTypeMarket, d("100.007"), d("1"), TIFImmediateOrCancel); err != nil {
		t.Errorf("market order refused for its ignored price: %v", err)
	}
}

// TestInstrument_RoundingClampsInsteadOfWrapping: the rounding conversions still round,
// but a value past int64 stops at the limit rather than coming back small.
func TestInstrument_RoundingClampsInsteadOfWrapping(t *testing.T) {
	inst := NewInstrument("BTC-USD", d("0.01"), d("0.001"))
	for v, want := range map[string]int64{
		"100.007": 10001, "0.004": 0, "0.005": 1, "-100.007": -10001,
		"184467440737095516.17": math.MaxInt64, "-184467440737095516.17": math.MinInt64,
		"1e999999999": math.MaxInt64, "1e-999999999": 0,
	} {
		if got := inst.PriceToTicks(d(v)); got != want {
			t.Errorf("PriceToTicks(%s) = %d, want %d", v, got, want)
		}
	}
}
