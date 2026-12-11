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
	"math/bits"
	"slices"
	"strconv"
	"sync"
)

// ////////////////////////////////////////////////////////////////////////////////// //

// Data contains dataset with samples
//
// Data is safe for concurrent use. Its zero value is ready to use without
// initialization and works as an unbounded dataset. Data must not be copied
// after first use
type Data struct {
	items    dataset
	capacity int
	mu       sync.RWMutex
}

type dataset []uint64

// ////////////////////////////////////////////////////////////////////////////////// //

// NewData creates new Data struct with dataset capacity. Capacity less than or
// equal to zero makes dataset unbounded
func NewData(capacity int) *Data {
	return &Data{capacity: capacity}
}

// ////////////////////////////////////////////////////////////////////////////////// //

// Add appends new value to dataset. If dataset capacity is set and exceeded,
// the oldest values are removed
func (d *Data) Add(v uint64) {
	d.mu.Lock()

	d.items = append(d.items, v)

	if d.capacity > 0 && len(d.items) > d.capacity {
		d.items = d.items[len(d.items)-d.capacity:]
	}

	d.mu.Unlock()
}

// Reset removes all data from dataset
func (d *Data) Reset() {
	d.mu.Lock()
	d.items = nil
	d.mu.Unlock()
}

// Len returns number of items in dataset
func (d *Data) Len() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.items)
}

// Cap returns dataset capacity as it was passed to NewData, so zero or negative
// value means unbounded dataset
func (d *Data) Cap() int {
	return d.capacity
}

// ////////////////////////////////////////////////////////////////////////////////// //

// Min returns the smallest value in dataset or 0 if dataset is empty. Zero is
// also a valid sample value, so use Len to tell an empty dataset apart
func (d *Data) Min() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.items) == 0 {
		return 0
	}

	v, _ := calcMinMax(d.items)

	return v
}

// Max returns the largest value in dataset or 0 if dataset is empty. Zero is
// also a valid sample value, so use Len to tell an empty dataset apart
func (d *Data) Max() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.items) == 0 {
		return 0
	}

	_, v := calcMinMax(d.items)

	return v
}

// Mean returns average value in dataset, rounded down to an integer. Returns 0
// if dataset is empty, so use Len to tell an empty dataset apart from a real
// zero mean
func (d *Data) Mean() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.items) == 0 {
		return 0
	}

	return calcMean(d.items)
}

// StdDevP returns standard deviation population from dataset, truncated to an
// integer. Returns 0 if dataset is empty
//
// The result is the exact truncated value, computed with integer arithmetic
func (d *Data) StdDevP() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.items) == 0 {
		return 0
	}

	return calcStdDev(d.items, true)
}

// StdDevS returns standard deviation sample from dataset, truncated to an
// integer. Returns 0 if dataset has fewer than two values
//
// The result is the exact truncated value, computed with integer arithmetic
func (d *Data) StdDevS() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.items) == 0 {
		return 0
	}

	return calcStdDev(d.items, false)
}

// Percentile returns slice with values from the dataset for given percentages.
// It uses the nearest-rank method, clamps percentages to [0, 100] and returns 0
// for NaN. "Exact" means the rank is computed from the shortest round-tripping
// decimal of each float argument, not from the binary value it stores. This is
// a documented caveat, not a bug: Percentile(100.0/3) uses 33.333333333333336
// rather than the mathematical 100/3, so it does not always return the
// mathematically intended percentile. The result has one value per requested
// percentage, and all values are 0 if dataset is empty
func (d *Data) Percentile(percentages ...float64) []uint64 {
	if len(percentages) == 0 {
		return []uint64{}
	}

	result := make([]uint64, len(percentages))

	d.mu.RLock()
	sorted := slices.Clone(d.items)
	d.mu.RUnlock()

	if len(sorted) == 0 {
		return result
	}

	slices.Sort(sorted)

	for i, p := range percentages {
		if math.IsNaN(p) {
			continue
		}

		p = math.Min(math.Max(p, 0), 100)

		result[i] = sorted[calcRank(p, len(sorted))-1]
	}

	return result
}

// ////////////////////////////////////////////////////////////////////////////////// //

// calcMinMax calculates min and max in a single pass. Items must not be empty
func calcMinMax(items dataset) (uint64, uint64) {
	lowest, highest := items[0], items[0]

	for _, v := range items {
		lowest = minU64(lowest, v)
		highest = maxU64(highest, v)
	}

	return lowest, highest
}

// calcMean calculates mean rounded down. It is computed from a 128-bit sum, so
// it cannot overflow. Items must not be empty
func calcMean(items dataset) uint64 {
	var sumLo, sumHi uint64

	for _, v := range items {
		var carry uint64
		sumLo, carry = bits.Add64(sumLo, v, 0)
		sumHi += carry
	}

	// The sum is below len(items) * 2^64, so sumHi < len(items) and the
	// quotient fits in uint64. This keeps Div64 from panicking
	mean, _ := bits.Div64(sumHi, sumLo, uint64(len(items)))

	return mean
}

// calcStdDev calculates the exact population or sample standard deviation,
// truncated to an integer. With n items, S1 = sum(x) and S2 = sum(x^2), the
// variance is N/D where N = n*S2 - S1^2 and D = n^2 for population or
// n*(n-1) for sample. Fewer than two items give 0
//
// The sums are accumulated in 64-bit words with math/bits, so the loop does not
// allocate. Big integers are used only to finalize the result, because N can
// need more bits than any fixed width
func calcStdDev(items dataset, isPopulation bool) uint64 {
	if len(items) < 2 {
		return 0
	}

	// S1 is below n*2^64 < 2^127 and S2 is below n*2^128 < 2^191, so two and
	// three words hold them for any slice length
	var s1Lo, s1Hi uint64
	var s2W0, s2W1, s2W2 uint64

	for _, v := range items {
		var carry uint64

		s1Lo, carry = bits.Add64(s1Lo, v, 0)
		s1Hi += carry

		hi, lo := bits.Mul64(v, v)

		s2W0, carry = bits.Add64(s2W0, lo, 0)
		s2W1, carry = bits.Add64(s2W1, hi, carry)
		s2W2 += carry
	}

	sum := fromWords(s1Hi, s1Lo)
	sumSq := fromWords(s2W2, s2W1, s2W0)
	count := big.NewInt(int64(len(items)))

	// N is never negative by Cauchy-Schwarz
	num := new(big.Int).Mul(count, sumSq)
	num.Sub(num, new(big.Int).Mul(sum, sum))

	var den *big.Int

	if isPopulation {
		den = new(big.Int).Mul(count, count)
	} else {
		den = new(big.Int).Mul(count, big.NewInt(int64(len(items)-1)))
	}

	quo := num.Quo(num, den)

	// For real x >= 0 and integer k, k*k <= x iff k*k <= floor(x), so
	// floor(sqrt(x)) = isqrt(floor(x)). The result fits in uint64 because the
	// sample variance is at most (2^64-1)^2 / 2, so its square root is below 2^64
	return new(big.Int).Sqrt(quo).Uint64()
}

// fromWords returns the unsigned integer built from 64-bit words, most
// significant word first
func fromWords(words ...uint64) *big.Int {
	result := new(big.Int)
	var word big.Int

	for _, w := range words {
		result.Lsh(result, 64)
		result.Add(result, word.SetUint64(w))
	}

	return result
}

// calcRank returns the 1-based nearest rank of percentage p over n samples,
// which is ceil(p*n/100) clamped to [1, n]. The percentage is taken from its
// shortest round-tripping decimal, so 1.12 means exactly 1.12 and not the
// nearest binary float, and the product with n/100 is exact rational
// arithmetic. p must be in [0, 100], and a non-finite p panics
func calcRank(p float64, n int) int {
	// Shortest formatting of a finite float is always a decimal that parses, so
	// the check fails only for NaN and infinities
	pct, ok := new(big.Rat).SetString(strconv.FormatFloat(p, 'f', -1, 64))

	if !ok {
		panic("ministats: calcRank requires a finite percentage")
	}

	// ceil(num/den) = (num+den-1)/den, which is exact for num >= 0 and den > 0
	num := new(big.Int).Mul(pct.Num(), big.NewInt(int64(n)))
	den := new(big.Int).Mul(pct.Denom(), big.NewInt(100))

	rank := new(big.Int).Add(num, den)
	rank.Sub(rank, big.NewInt(1))
	rank.Quo(rank, den)

	return int(min(max(rank.Int64(), 1), int64(n)))
}

// minU64 returns the smaller of v1 and v2
func minU64(v1, v2 uint64) uint64 {
	if v1 < v2 {
		return v1
	}

	return v2
}

// maxU64 returns the larger of v1 and v2
func maxU64(v1, v2 uint64) uint64 {
	if v1 > v2 {
		return v1
	}

	return v2
}
