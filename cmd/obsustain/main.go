// Command obsustain drives one engine with a steady mix of orders for as long as it is
// told to, and prints the latency distribution of every interval.
//
// The benchmarks in pkg/matching stop after a second or a fixed count. This is for what
// they cannot show: whether latency drifts over minutes, and what a runtime setting
// such as GOGC does to the tail once the collector has settled (docs/CONFIG.md, "The Go
// runtime"). It measures the bare engine, not a venue: no queue, log, sink or socket.
// cmd/obsoak is the one that drives a venue.
//
//	go build -o obsustain ./cmd/obsustain
//	GOGC=800 ./obsustain -duration 10m -interval 1m
//
// Every sample includes one clock read, so the figures are an upper bound. The first
// line printed says what that read costs and the smallest step the clock can show,
// which on Windows is usually 100 ns.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/bits"
	"math/rand"
	"os"
	"runtime"
	"time"

	"github.com/intrepidkarthi/orderbook/pkg/matching"
	"github.com/intrepidkarthi/orderbook/pkg/types"
)

func main() {
	var c config
	flag.DurationVar(&c.duration, "duration", 5*time.Minute, "how long to run")
	flag.DurationVar(&c.interval, "interval", 30*time.Second, "how often to report")
	flag.IntVar(&c.resting, "resting", 20_000, "orders kept resting in the book")
	flag.Int64Var(&c.seed, "seed", 7, "random seed for the order mix")
	flag.Parse()
	if err := run(c, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "obsustain:", err)
		os.Exit(1)
	}
}

type config struct {
	duration, interval time.Duration
	resting            int
	seed               int64
}

// summary is what a whole run did.
type summary struct {
	ops, trades, refused uint64
	lat                  histogram
}

func run(c config, w io.Writer) error {
	if c.resting < 100 || c.interval <= 0 {
		return fmt.Errorf("want at least 100 resting orders and a positive interval")
	}
	s, err := newStream(c)
	if err != nil {
		return err
	}
	cost, step := clockCost()
	fmt.Fprintf(w, "%s %s/%s  %d CPUs  GOGC %q  clock read %d ns, smallest step %d ns\n",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), os.Getenv("GOGC"), cost, step)
	var total summary
	var cur histogram
	start := time.Now()
	from := start
	for {
		d, err := s.step(&total)
		if err != nil {
			return err
		}
		cur.add(d)
		total.lat.add(d)
		if total.ops&1023 != 0 {
			continue
		}
		at := time.Now()
		done := at.Sub(start) >= c.duration
		if at.Sub(from) < c.interval && !done {
			continue
		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Fprintf(w, "%8s  %s  %5.0fk ops/s  resting %d  heap %d MB  gc %d\n",
			at.Sub(start).Round(time.Second), cur.String(), float64(cur.n)/at.Sub(from).Seconds()/1000,
			s.e.Book().Count(), m.HeapAlloc>>20, m.NumGC)
		cur, from = histogram{}, time.Now()
		if done {
			break
		}
	}
	fmt.Fprintf(w, "%8s  %s  ops %d  trades %d  refused fill-or-kills %d\n",
		"total", total.lat.String(), total.ops, total.trades, total.refused)
	return nil
}

// clockCost measures the clock itself: the mean cost of a read and the smallest change
// two reads in a row can show.
func clockCost() (cost, step int64) {
	const n = 200_000
	step = int64(time.Hour)
	start := now()
	last := start
	for range n {
		t := now()
		if d := t - last; d > 0 {
			step = min(step, d)
		}
		last = t
	}
	return (last - start) / n, step
}

// stream is the order flow: about 44% new resting orders, 44% cancels and 12% takers, a
// sixth of them fill-or-kill, around a book held at a fixed size.
type stream struct {
	c    config
	e    *matching.Engine
	rng  *rand.Rand
	live []resting
	buf  []types.Trade
}

type resting struct {
	id   int64
	user string
}

func newStream(c config) (*stream, error) {
	cfg := matching.DefaultConfig("SUSTAIN")
	cfg.MaxOrders = max(cfg.MaxOrders, 2*c.resting)
	s := &stream{c: c, e: matching.NewEngine(cfg), rng: rand.New(rand.NewSource(c.seed)), buf: make([]types.Trade, 0, 256)}
	var warm summary
	for s.e.Book().Count() < c.resting {
		if _, err := s.rest(&warm); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *stream) step(t *summary) (time.Duration, error) {
	t.ops++
	r := s.rng.Intn(100)
	switch {
	case r < 12:
		return s.take(r < 2, t)
	case s.e.Book().Count() > s.c.resting:
		return s.cancel(), nil
	default:
		return s.rest(t)
	}
}

func (s *stream) order(side types.Side, price, qty int64, tif types.TimeInForce) (*types.Order, error) {
	return types.NewOrder(users[s.rng.Intn(len(users))], "SUSTAIN", side, types.OrderTypeLimit, price, qty, tif)
}

func (s *stream) rest(t *summary) (time.Duration, error) {
	side, price := types.SideBuy, 99_999-s.rng.Int63n(500)
	if s.rng.Intn(2) == 0 {
		side, price = types.SideSell, 100_001+s.rng.Int63n(500)
	}
	o, err := s.order(side, price, 1+s.rng.Int63n(20), types.TIFGoodTillCancel)
	if err != nil {
		return 0, err
	}
	d, _ := s.match(o, t)
	s.live = append(s.live, resting{o.ID, o.UserID})
	return d, nil
}

func (s *stream) take(fok bool, t *summary) (time.Duration, error) {
	side, price := types.SideBuy, int64(100_010)
	if s.rng.Intn(2) == 0 {
		side, price = types.SideSell, 99_990
	}
	qty, tif := 1+s.rng.Int63n(60), types.TIFImmediateOrCancel
	if fok {
		qty, tif = 1+s.rng.Int63n(800), types.TIFFillOrKill
	}
	o, err := s.order(side, price, qty, tif)
	if err != nil {
		return 0, err
	}
	d, status := s.match(o, t)
	if fok && status == types.OrderStatusRejected {
		t.refused++
	}
	return d, nil
}

func (s *stream) match(o *types.Order, t *summary) (time.Duration, types.OrderStatus) {
	start := now()
	var status types.OrderStatus
	s.buf, status, _ = s.e.Match(o, s.buf[:0])
	d := time.Duration(now() - start)
	t.trades += uint64(len(s.buf))
	return d, status
}

// cancel pulls a random order that is still resting. Ones that have since traded are
// dropped from the list outside the timed region.
func (s *stream) cancel() time.Duration {
	for {
		i := s.rng.Intn(len(s.live))
		r := s.live[i]
		s.live[i] = s.live[len(s.live)-1]
		s.live = s.live[:len(s.live)-1]
		if _, ok := s.e.Book().Get(r.id); !ok {
			continue
		}
		start := now()
		_, _ = s.e.Cancel(r.id, r.user)
		return time.Duration(now() - start)
	}
}

var users = func() []string {
	u := make([]string, 64)
	for i := range u {
		u[i] = fmt.Sprintf("u%d", i)
	}
	return u
}()

// histogram counts durations in nanoseconds, 32 buckets to each power of two, so a
// quantile reads at most about 3% low and a run of any length costs the same memory.
type histogram struct {
	buckets [60 * 32]uint64
	n       uint64
	max     time.Duration
}

func bucketOf(ns uint64) int {
	if ns < 32 {
		return int(ns)
	}
	shift := bits.Len64(ns) - 6
	return (shift+1)*32 + int(ns>>shift) - 32
}

func bucketFloor(i int) uint64 {
	if i < 32 {
		return uint64(i)
	}
	return uint64(i%32+32) << (i/32 - 1)
}

func (h *histogram) add(d time.Duration) {
	h.buckets[bucketOf(uint64(max(d, 0)))]++
	h.n++
	h.max = max(h.max, d)
}

func (h *histogram) quantile(q float64) uint64 {
	want, seen := uint64(q*float64(h.n)), uint64(0)
	for i, c := range h.buckets {
		if seen += c; seen > want {
			return bucketFloor(i)
		}
	}
	return uint64(h.max)
}

func (h *histogram) String() string {
	return fmt.Sprintf("p50 %d  p99 %d  p99.9 %d  p99.99 %d  max %d ns",
		h.quantile(.5), h.quantile(.99), h.quantile(.999), h.quantile(.9999), h.max.Nanoseconds())
}
