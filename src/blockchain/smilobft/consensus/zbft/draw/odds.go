package draw

import "math/big"

func binom(n, k int) *big.Int { return new(big.Int).Binomial(int64(n), int64(k)) }

// binomialTail is P(X >= k) for X ~ Bin(n, a/b), as an exact rational turned into a float64.
func binomialTail(n, k int, a, b uint64) float64 {
	A, B := new(big.Int).SetUint64(a), new(big.Int).SetUint64(b)
	rest := new(big.Int).Sub(B, A)
	sum := new(big.Int)
	for i := k; i <= n; i++ {
		term := binom(n, i)
		term.Mul(term, new(big.Int).Exp(A, big.NewInt(int64(i)), nil))
		term.Mul(term, new(big.Int).Exp(rest, big.NewInt(int64(n-i)), nil))
		sum.Add(sum, term)
	}
	den := new(big.Int).Exp(B, big.NewInt(int64(n)), nil)
	f, _ := new(big.Rat).SetFrac(sum, den).Float64()
	return f
}

// hypergeometricTail is P(X >= k) for X the number of adversarial seats among n drawn without replacement from s seats of
// which adv are adversarial, exact then a float64.
func hypergeometricTail(n, k int, s, adv uint64) float64 {
	S, ADV := int(s), int(adv)
	sum := new(big.Int)
	for i := k; i <= n && i <= ADV; i++ {
		if n-i > S-ADV {
			continue
		}
		term := binom(ADV, i)
		term.Mul(term, binom(S-ADV, n-i))
		sum.Add(sum, term)
	}
	f, _ := new(big.Rat).SetFrac(sum, binom(S, n)).Float64()
	return f
}
