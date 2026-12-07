package cmn

import "math/big"

// BigMin returns the smaller of x or y (math.BigMin of go-ethereum, which 1.14.12 removes).
func BigMin(x, y *big.Int) *big.Int {
	if x.Cmp(y) > 0 {
		return y
	}
	return x
}

// BigMax returns the larger of x or y (math.BigMax of go-ethereum, which 1.14.12 removes).
func BigMax(x, y *big.Int) *big.Int {
	if x.Cmp(y) < 0 {
		return y
	}
	return x
}
