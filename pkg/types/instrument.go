package types

import (
	"fmt"
	"math"

	"github.com/shopspring/decimal"
)

// Instrument defines the price/size grid for a symbol and converts between human
// decimals (at the API boundary) and the integer ticks/lots the engine works in
// internally. Integers are exact and fast — the production choice — while
// decimals stay only at the edge for parsing and display.
type Instrument struct {
	Symbol   string
	TickSize decimal.Decimal // smallest price increment, e.g. 0.01
	LotSize  decimal.Decimal // smallest quantity increment, e.g. 0.001
}

// NewInstrument builds an instrument; zero tick/lot default to 1.
func NewInstrument(symbol string, tickSize, lotSize decimal.Decimal) Instrument {
	if tickSize.IsZero() {
		tickSize = decimal.NewFromInt(1)
	}
	if lotSize.IsZero() {
		lotSize = decimal.NewFromInt(1)
	}
	return Instrument{Symbol: symbol, TickSize: tickSize, LotSize: lotSize}
}

// PriceToTicks converts a decimal price to the NEAREST tick, for display and for
// market data. It is the wrong call for a client's order: rounding moves a limit
// price the client chose. Use PriceToTicksExact there. A price beyond int64 ticks
// clamps to the int64 limit instead of wrapping.
func (in Instrument) PriceToTicks(p decimal.Decimal) int64 {
	return nearestSteps(p, in.TickSize)
}

// PriceToTicksExact converts a decimal price to integer ticks, or refuses it:
// ErrOffGrid if it is not a whole number of ticks, ErrGridOverflow if the number of
// ticks does not fit int64. It does not check the sign.
func (in Instrument) PriceToTicksExact(p decimal.Decimal) (int64, error) {
	n, err := exactSteps(p, in.TickSize)
	if err != nil {
		return 0, fmt.Errorf("price: %w", err)
	}
	return n, nil
}

// TicksToPrice converts integer ticks back to a decimal price.
func (in Instrument) TicksToPrice(t int64) decimal.Decimal {
	return in.TickSize.Mul(decimal.NewFromInt(t))
}

// QtyToLots converts a decimal quantity to the NEAREST lot. Like PriceToTicks it is
// for display and market data; use QtyToLotsExact for a client's order. A quantity
// beyond int64 lots clamps to the int64 limit instead of wrapping.
func (in Instrument) QtyToLots(q decimal.Decimal) int64 {
	return nearestSteps(q, in.LotSize)
}

// QtyToLotsExact converts a decimal quantity to integer lots, or refuses it with
// ErrOffGrid or ErrGridOverflow, as PriceToTicksExact does for a price.
func (in Instrument) QtyToLotsExact(q decimal.Decimal) (int64, error) {
	n, err := exactSteps(q, in.LotSize)
	if err != nil {
		return 0, fmt.Errorf("quantity: %w", err)
	}
	return n, nil
}

// LotsToQty converts integer lots back to a decimal quantity.
func (in Instrument) LotsToQty(l int64) decimal.Decimal {
	return in.LotSize.Mul(decimal.NewFromInt(l))
}

// NewOrder builds a validated order from decimal price/quantity, converting to
// ticks/lots at this instrument's grid — the ergonomic boundary constructor. A price
// or quantity off the grid, or too large for it, is refused (ErrOffGrid,
// ErrGridOverflow) and never rounded: a rounded buy limit can trade above the price
// the client sent. A market order's price is ignored.
func (in Instrument) NewOrder(userID string, side Side, orderType OrderType, price, quantity decimal.Decimal, tif TimeInForce) (*Order, error) {
	var priceTicks int64
	if orderType != OrderTypeMarket {
		var err error
		if priceTicks, err = in.PriceToTicksExact(price); err != nil {
			return nil, err
		}
	}
	lots, err := in.QtyToLotsExact(quantity)
	if err != nil {
		return nil, err
	}
	return NewOrder(userID, in.Symbol, side, orderType, priceTicks, lots, tif)
}

// stepRange places |v|/step against int64 from the digit counts alone: 1 if it is
// certainly beyond int64, -1 if it is certainly under a tenth of a step, 0 if it has
// to be divided to know. Dividing first would let a short string such as "1e999999999"
// ask for a billion-digit integer.
func stepRange(v, step decimal.Decimal) int {
	magnitude := func(d decimal.Decimal) int64 { return int64(d.NumDigits()) + int64(d.Exponent()) }
	switch diff := magnitude(v) - magnitude(step); {
	case diff > 20: // |v|/step > 10^19 > MaxInt64
		return 1
	case diff < -1: // |v|/step < 10^-1
		return -1
	}
	return 0
}

// exactSteps returns v/step when that is a whole number that fits int64. It uses the
// remainder and not Div, which rounds to 16 places and would hide a smaller one.
func exactSteps(v, step decimal.Decimal) (int64, error) {
	if v.IsZero() {
		return 0, nil
	}
	switch stepRange(v, step) {
	case 1:
		return 0, ErrGridOverflow
	case -1:
		return 0, ErrOffGrid
	}
	q, r := v.QuoRem(step, 0)
	if !r.IsZero() {
		return 0, ErrOffGrid
	}
	if !q.BigInt().IsInt64() {
		return 0, ErrGridOverflow
	}
	return q.IntPart(), nil
}

// nearestSteps returns v/step rounded to the nearest whole number, clamped to int64.
func nearestSteps(v, step decimal.Decimal) int64 {
	if v.IsZero() {
		return 0
	}
	limit := int64(math.MaxInt64)
	if v.Sign() != step.Sign() {
		limit = math.MinInt64
	}
	switch stepRange(v, step) {
	case 1:
		return limit
	case -1:
		return 0
	}
	n := v.Div(step).Round(0)
	if !n.BigInt().IsInt64() {
		return limit
	}
	return n.IntPart()
}
