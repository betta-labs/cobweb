package usage

import (
	"math"
	"testing"
)

func TestCalculateCostWithCache(t *testing.T) {
	// Input: $10 / 1M, Output: $30 / 1M.
	// Total input = 1000 (300 uncached, 500 cache read, 200 cache creation), Output = 100.
	// Default multipliers: cache_read = 0.1x ($1/1M), cache_create = 1.25x ($12.5/1M).
	// Cost = 300*10/1e6 + 500*1/1e6 + 200*12.5/1e6 + 100*30/1e6
	//      = 0.003 + 0.0005 + 0.0025 + 0.003 = 0.009.
	got := CalculateCostWithCache(1000, 500, 200, 100, 10.0, 30.0, nil, nil, 1.0)
	if math.Abs(got-0.009) > 1e-9 {
		t.Fatalf("CalculateCostWithCache default = %.10f, want 0.009", got)
	}

	// Custom cache override prices: read = $0.50 / 1M, create = $15.0 / 1M.
	// Cost = 300*10/1e6 + 500*0.5/1e6 + 200*15/1e6 + 100*30/1e6
	//      = 0.003 + 0.00025 + 0.003 + 0.003 = 0.00925.
	cr := 0.50
	cc := 15.0
	gotCustom := CalculateCostWithCache(1000, 500, 200, 100, 10.0, 30.0, &cr, &cc, 1.0)
	if math.Abs(gotCustom-0.00925) > 1e-9 {
		t.Fatalf("CalculateCostWithCache custom = %.10f, want 0.00925", gotCustom)
	}
}
