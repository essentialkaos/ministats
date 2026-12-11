package ministats

// ////////////////////////////////////////////////////////////////////////////////// //
//                                                                                    //
//                         Copyright (c) 2024 ESSENTIAL KAOS                          //
//      Apache License, Version 2.0 <https://www.apache.org/licenses/LICENSE-2.0>     //
//                                                                                    //
// ////////////////////////////////////////////////////////////////////////////////// //

import (
	"math"
	"math/big"
	"math/rand/v2"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/essentialkaos/check"
)

// ////////////////////////////////////////////////////////////////////////////////// //

func Test(t *testing.T) { TestingT(t) }

type MinistatsSuite struct{}

// ////////////////////////////////////////////////////////////////////////////////// //

var _ = Suite(&MinistatsSuite{})

// ////////////////////////////////////////////////////////////////////////////////// //

// heapInUse runs a full GC and returns the number of bytes in use on the heap
func heapInUse() uint64 {
	runtime.GC()

	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)

	return stats.HeapAlloc
}

// ////////////////////////////////////////////////////////////////////////////////// //

// percentilesValid reports whether values are non-decreasing and every value is
// within [0, maxSample]
func percentilesValid(values []uint64, maxSample uint64) bool {
	for i, v := range values {
		if v > maxSample {
			return false
		}

		if i > 0 && v < values[i-1] {
			return false
		}
	}

	return true
}

// panicValue calls fn and returns the value it panicked with, or nil if fn
// returned normally
func panicValue(fn func()) (value any) {
	defer func() {
		value = recover()
	}()

	fn()

	return nil
}

// ////////////////////////////////////////////////////////////////////////////////// //

// calcStdDevReference is the all-big.Int implementation that calcStdDev replaced.
// It is kept as the reference for the differential test
func calcStdDevReference(items dataset, isPopulation bool) uint64 {
	if len(items) < 2 {
		return 0
	}

	var sum, sumSq, term big.Int

	for _, v := range items {
		term.SetUint64(v)
		sum.Add(&sum, &term)

		term.Mul(&term, &term)
		sumSq.Add(&sumSq, &term)
	}

	count := big.NewInt(int64(len(items)))

	num := new(big.Int).Mul(count, &sumSq)
	num.Sub(num, new(big.Int).Mul(&sum, &sum))

	var den *big.Int

	if isPopulation {
		den = new(big.Int).Mul(count, count)
	} else {
		den = new(big.Int).Mul(count, big.NewInt(int64(len(items)-1)))
	}

	quo := num.Quo(num, den)

	return new(big.Int).Sqrt(quo).Uint64()
}

// randomDataset returns a random dataset drawn from one of several distributions:
// full-range values, two values with a spread near 2^26 or 2^53, datasets with a
// perfect-square population variance, small values, extremes and large datasets
func randomDataset(r *rand.Rand) dataset {
	switch r.IntN(6) {
	case 0:
		items := make(dataset, 2+r.IntN(63))

		for i := range items {
			items[i] = r.Uint64()
		}

		return items

	case 1:
		spreads := []uint64{1 << 26, 1 << 53}
		spread := spreads[r.IntN(len(spreads))] + r.Uint64N(7) - 3

		return randomTwoValued(r, spread, 2+r.IntN(63))

	case 2:
		// Half of the values are base and half are base+2k, so the population
		// variance is exactly k^2
		k := 1 + r.Uint64N(math.MaxUint64/2)
		base := r.Uint64N(math.MaxUint64 - 2*k + 1)
		items := make(dataset, 2*(1+r.IntN(32)))

		for i := range items {
			items[i] = base

			if i >= len(items)/2 {
				items[i] = base + 2*k
			}
		}

		return items

	case 3:
		items := make(dataset, 2+r.IntN(19))

		for i := range items {
			items[i] = r.Uint64N(11)
		}

		return items

	case 4:
		values := []uint64{0, math.MaxUint64}
		items := make(dataset, 2+r.IntN(63))

		for i := range items {
			items[i] = values[r.IntN(len(values))]
		}

		return items

	default:
		n := 500 + r.IntN(1000)

		if r.IntN(2) == 0 {
			items := make(dataset, n)

			for i := range items {
				items[i] = r.Uint64()
			}

			return items
		}

		return randomTwoValued(r, 1<<53, n)
	}
}

// randomTwoValued returns n values, each either a random base or base+spread,
// where base+spread never overflows uint64
func randomTwoValued(r *rand.Rand, spread uint64, n int) dataset {
	base := r.Uint64N(math.MaxUint64 - spread + 1)
	items := make(dataset, n)

	for i := range items {
		items[i] = base

		if r.IntN(2) == 0 {
			items[i] = base + spread
		}
	}

	return items
}

// ////////////////////////////////////////////////////////////////////////////////// //

func (s *MinistatsSuite) TestBasic(c *C) {
	d := NewData(3)

	c.Assert(d.Min(), Equals, uint64(0))
	c.Assert(d.Max(), Equals, uint64(0))
	c.Assert(d.Cap(), Equals, 3)
	c.Assert(d.Len(), Equals, 0)

	d.Add(1)
	d.Add(5)
	d.Add(3)

	c.Assert(d.Min(), Equals, uint64(1))
	c.Assert(d.Max(), Equals, uint64(5))
	c.Assert(d.Len(), Equals, 3)

	d.Add(2)
	d.Add(4)

	c.Assert(d.Min(), Equals, uint64(2))
	c.Assert(d.Max(), Equals, uint64(4))

	d.Reset()

	c.Assert(d.Min(), Equals, uint64(0))
	c.Assert(d.Max(), Equals, uint64(0))
}

func (s *MinistatsSuite) TestMin(c *C) {
	d := NewData(5)

	c.Assert(d.Min(), Equals, uint64(0))

	d.Add(1)
	d.Add(6)
	d.Add(12)
	d.Add(3)
	d.Add(5)

	c.Assert(d.Min(), Equals, uint64(1))
}

func (s *MinistatsSuite) TestMax(c *C) {
	d := NewData(5)

	c.Assert(d.Max(), Equals, uint64(0))

	d.Add(1)
	d.Add(6)
	d.Add(12)
	d.Add(3)
	d.Add(5)

	c.Assert(d.Max(), Equals, uint64(12))
}

func (s *MinistatsSuite) TestMean(c *C) {
	d := NewData(5)

	c.Assert(d.Mean(), Equals, uint64(0))

	d.Add(1)
	d.Add(6)
	d.Add(12)
	d.Add(3)
	d.Add(5)

	c.Assert(d.Mean(), Equals, uint64(5))
}

func (s *MinistatsSuite) TestMeanOverflow(c *C) {
	d := NewData(0)

	d.Add(1 << 63)
	d.Add(1 << 63)

	c.Assert(d.Mean(), Equals, uint64(9223372036854775808))

	d.Reset()

	for i := 0; i < 3; i++ {
		d.Add(math.MaxUint64)
	}

	c.Assert(d.Mean(), Equals, uint64(math.MaxUint64))
}

func (s *MinistatsSuite) TestMeanTruncates(c *C) {
	d := NewData(0)

	d.Add(1)
	d.Add(2)

	c.Assert(d.Mean(), Equals, uint64(1))
}

func (s *MinistatsSuite) TestStdDev(c *C) {
	d := NewData(5)

	c.Assert(d.StdDevS(), Equals, uint64(0))
	c.Assert(d.StdDevP(), Equals, uint64(0))

	d.Add(5)
	d.Add(10)
	d.Add(50)
	d.Add(20)
	d.Add(5)

	c.Assert(d.StdDevS(), Equals, uint64(18))
	c.Assert(d.StdDevP(), Equals, uint64(16))
}

func (s *MinistatsSuite) TestStdDevOverflow(c *C) {
	d := NewData(0)

	d.Add(0)
	d.Add(1 << 32)

	c.Assert(d.StdDevP(), Equals, uint64(2147483648))
	c.Assert(d.StdDevS(), Equals, uint64(3037000499))
}

func (s *MinistatsSuite) TestStdDevLargeOffset(c *C) {
	d := NewData(0)

	d.Add(1<<60 + 1000)
	d.Add(1<<60 + 1002)

	c.Assert(d.StdDevP(), Equals, uint64(1))
	c.Assert(d.StdDevS(), Equals, uint64(1))
}

func (s *MinistatsSuite) TestStdDevSingleSample(c *C) {
	d := NewData(5)

	d.Add(42)

	c.Assert(d.StdDevS(), Equals, uint64(0))
	c.Assert(d.StdDevP(), Equals, uint64(0))
}

func (s *MinistatsSuite) TestStdDevExact(c *C) {
	// Sample variance is exactly 49, while population variance is 43.55, so the
	// result must be the floor of the square root in both cases
	d := NewData(0)

	for _, v := range []uint64{0, 0, 0, 0, 0, 0, 14, 14, 14} {
		d.Add(v)
	}

	c.Assert(d.StdDevS(), Equals, uint64(7))
	c.Assert(d.StdDevP(), Equals, uint64(6))

	// Spread 2^26-2 makes the sample variance exactly (2^26-2)^2 / 4
	const spread = 1<<26 - 2

	d = NewData(0)
	d.Add(0)

	for i := 0; i < 3; i++ {
		d.Add(spread)
	}

	c.Assert(d.StdDevS(), Equals, uint64(33554431))

	// Population variance of five 0s and five values of spread is spread^2 / 4
	d = NewData(0)

	for i := 0; i < 5; i++ {
		d.Add(0)
		d.Add(spread)
	}

	c.Assert(d.StdDevP(), Equals, uint64(33554431))
}

// TestStdDevLargeSpread checks the exact result at a spread of 2^53. The sample
// variance of {0, 2^53, 2^53} is 2^106 / 3, so the result is floor(2^53 / sqrt(3))
func (s *MinistatsSuite) TestStdDevLargeSpread(c *C) {
	d := NewData(0)

	d.Add(0)
	d.Add(1 << 53)
	d.Add(1 << 53)

	c.Assert(d.StdDevS(), Equals, uint64(5200308914369308))
}

// TestStdDevDifferential compares calcStdDev with calcStdDevReference over a
// seeded random sweep, so any change in the arithmetic shows up as a mismatch
func (s *MinistatsSuite) TestStdDevDifferential(c *C) {
	const sweeps = 20000

	edges := []dataset{
		{0, math.MaxUint64},
		{math.MaxUint64, math.MaxUint64, 0},
		{0, 0, 1 << 53, 1 << 53},
		{1 << 26, 1<<26 + 2},
	}

	// The seed is fixed so that the sweep is reproducible, which is not a security use
	r := rand.New(rand.NewPCG(20260, 1212)) //nolint:gosec // G404: seeded test PRNG
	mismatches := 0

	for i := 0; i < sweeps+len(edges); i++ {
		var items dataset

		if i < len(edges) {
			items = edges[i]
		} else {
			items = randomDataset(r)
		}

		for _, isPopulation := range []bool{true, false} {
			got := calcStdDev(items, isPopulation)
			want := calcStdDevReference(items, isPopulation)

			if got != want {
				mismatches++
			}
		}
	}

	c.Assert(mismatches, Equals, 0)
}

func (s *MinistatsSuite) TestPercentile(c *C) {
	d := NewData(300)

	p := d.Percentile(1, 5, 90, 95, 99)

	c.Assert(p, HasLen, 5)
	c.Assert(p, DeepEquals, []uint64{0, 0, 0, 0, 0})

	// No percentages gives a non-nil empty slice
	c.Assert(d.Percentile(), DeepEquals, []uint64{})

	for i := 0; i <= 280; i++ {
		d.Add(uint64(i))
	}

	p = d.Percentile(0, 1, 5, 95, 99, 99.999)

	c.Assert(p, HasLen, 6)
	c.Assert(p, DeepEquals, []uint64{0, 2, 14, 266, 278, 280})

	d.Add(300)

	p = d.Percentile(0, 1, 5, 95, 99, 99.999)

	c.Assert(p, HasLen, 6)
	c.Assert(p, DeepEquals, []uint64{0, 2, 14, 267, 279, 300})
}

func (s *MinistatsSuite) TestPercentileRank(c *C) {
	d := NewData(0)

	for i := 0; i < 100; i++ {
		d.Add(uint64(i))
	}

	c.Assert(d.Percentile(7), DeepEquals, []uint64{6})
	c.Assert(d.Percentile(0, 1, 50, 100), DeepEquals, []uint64{0, 0, 49, 99})
	c.Assert(d.Percentile(-5, 150), DeepEquals, []uint64{0, 99})
}

func (s *MinistatsSuite) TestPercentileNearInteger(c *C) {
	d := NewData(0)

	for i := 0; i < 100; i++ {
		d.Add(uint64(i))
	}

	// 50.00000001% of 100 samples is rank 50.00000001, so the nearest rank is 51
	c.Assert(d.Percentile(50.00000001), DeepEquals, []uint64{50})

	d = NewData(0)

	for i := 0; i < 100000; i++ {
		d.Add(uint64(i))
	}

	// 50.000000001% of 100000 samples is rank 50000.000001, so the nearest rank is 50001
	c.Assert(d.Percentile(50.000000001), DeepEquals, []uint64{50000})
}

func (s *MinistatsSuite) TestPercentileDecimalRank(c *C) {
	d := NewData(0)

	for i := 0; i < 625; i++ {
		d.Add(uint64(i))
	}

	// 1.12% of 625 samples is exactly rank 7, so the value is at index 6
	c.Assert(d.Percentile(1.12), DeepEquals, []uint64{6})

	d = NewData(0)

	for i := 0; i < 10000; i++ {
		d.Add(uint64(i))
	}

	// 0.07% of 10000 samples is exactly rank 7, so the value is at index 6
	c.Assert(d.Percentile(0.07), DeepEquals, []uint64{6})
}

func (s *MinistatsSuite) TestCalcRankNonFinite(c *C) {
	for _, p := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		panicked := panicValue(func() { calcRank(p, 10) })

		c.Assert(panicked, Equals, "ministats: calcRank requires a finite percentage")
	}
}

func (s *MinistatsSuite) TestPercentileNaN(c *C) {
	d := NewData(0)

	for i := 0; i < 100; i++ {
		d.Add(uint64(i))
	}

	c.Assert(d.Percentile(math.NaN(), 50), DeepEquals, []uint64{0, 49})

	// Lock must be released after NaN input, so writes must not block
	done := make(chan struct{})

	go func() {
		d.Add(100)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		c.Fatal("Add blocked after Percentile call with NaN")
	}

	c.Assert(d.Len(), Equals, 101)
}

func (s *MinistatsSuite) TestZeroValue(c *C) {
	var d Data

	c.Assert(d.Len(), Equals, 0)
	c.Assert(d.Cap(), Equals, 0)
	c.Assert(d.Min(), Equals, uint64(0))

	d.Add(1)
	d.Add(5)

	c.Assert(d.Len(), Equals, 2)
	c.Assert(d.Min(), Equals, uint64(1))
	c.Assert(d.Max(), Equals, uint64(5))
}

func (s *MinistatsSuite) TestUnbounded(c *C) {
	for _, capacity := range []int{0, -1} {
		d := NewData(capacity)

		for i := 0; i < 1000; i++ {
			d.Add(uint64(i))
		}

		c.Assert(d.Cap(), Equals, capacity)
		c.Assert(d.Len(), Equals, 1000)
		c.Assert(d.Min(), Equals, uint64(0))
		c.Assert(d.Max(), Equals, uint64(999))
	}
}

func (s *MinistatsSuite) TestResetReleasesBackingArray(c *C) {
	if testing.Short() {
		c.Skip("heap measurement is skipped in short mode")
	}

	const samples = 1 << 20

	// Keeping the backing array alive would retain at least samples*8 bytes.
	// The threshold is an eighth of that, so measurement noise cannot hit it
	const naiveRetention = samples * 8
	const threshold = naiveRetention / 8

	d := NewData(0)
	before := heapInUse()

	for i := 0; i < samples; i++ {
		d.Add(uint64(i))
	}

	d.Reset()

	after := heapInUse()

	// Keep d reachable during measurement, as a long-lived reused dataset would
	runtime.KeepAlive(d)

	var retained uint64

	if after > before {
		retained = after - before
	}

	c.Assert(retained < threshold, Equals, true,
		Commentf("Reset retained %d bytes, threshold is %d", retained, threshold))
}

func (s *MinistatsSuite) TestResetThenAdd(c *C) {
	d := NewData(3)

	d.Add(1)
	d.Add(2)
	d.Add(3)
	d.Reset()

	c.Assert(d.Len(), Equals, 0)

	d.Add(10)
	d.Add(20)
	d.Add(30)
	d.Add(40)

	c.Assert(d.Len(), Equals, 3)
	c.Assert(d.Min(), Equals, uint64(20))
	c.Assert(d.Max(), Equals, uint64(40))
}

func (s *MinistatsSuite) TestConcurrentAccess(c *C) {
	const (
		writers          = 4
		samplesPerWriter = 500
		readers          = 2
		windowSize       = 100
		maxSample        = writers*samplesPerWriter - 1
	)

	d := NewData(windowSize)

	var writersWG, readersWG sync.WaitGroup
	var badPercentiles atomic.Int64

	stop := make(chan struct{})

	for r := 0; r < readers; r++ {
		readersWG.Add(1)

		go func() {
			defer readersWG.Done()

			for {
				select {
				case <-stop:
					return
				default:
				}

				_ = d.Len()
				_ = d.Min()
				_ = d.Max()
				_ = d.Mean()
				_ = d.StdDevP()
				_ = d.StdDevS()

				// All values come from one sorted snapshot, so they are
				// non-decreasing and every one is at most maxSample
				values := d.Percentile(0, 10, 50, 90, 99, 100)

				if !percentilesValid(values, maxSample) {
					badPercentiles.Add(1)
				}
			}
		}()
	}

	for w := 0; w < writers; w++ {
		writersWG.Add(1)

		go func(base uint64) {
			defer writersWG.Done()

			for i := uint64(0); i < samplesPerWriter; i++ {
				d.Add(base*samplesPerWriter + i)
			}
		}(uint64(w))
	}

	writersWG.Wait()
	close(stop)
	readersWG.Wait()

	c.Assert(badPercentiles.Load(), Equals, int64(0))
	c.Assert(d.Len(), Equals, windowSize)
}
