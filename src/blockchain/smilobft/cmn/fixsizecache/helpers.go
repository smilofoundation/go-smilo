package fixsizecache

import (
	"encoding/binary"
	"math"

	"github.com/ethereum/go-ethereum/common"
)

// HashKey calculates the bucket index of a key. The keys are hashes, which are uniform already: upstream hashes them
// again with farmhash, which go-smilo does not vendor; the first 8 bytes do the same for the distribution.
func HashKey(key common.Hash) uint {
	return uint(binary.BigEndian.Uint64(key[:8]))
}

// isPrime checks if a number is prime
func isPrime(n int) bool {
	if n <= 1 {
		return false
	}
	if n <= 3 {
		return true
	}
	if n%2 == 0 || n%3 == 0 {
		return false
	}
	for i := 5; float64(i) <= math.Sqrt(float64(n)); i += 6 {
		if n%i == 0 || n%(i+2) == 0 {
			return false
		}
	}
	return true
}

// NextPrime returns the smallest prime number greater than or equal to n
func NextPrime(n int) uint {
	if n <= 2 {
		return 2
	}
	for {
		if isPrime(n) {
			return uint(n)
		}
		n++
	}
}

// PreviousPrime returns the largest prime number less than or equal to n
func PreviousPrime(n int) uint {
	for {
		if n <= 2 {
			return 2
		}
		if isPrime(n) {
			return uint(n)
		}
		n--
	}
}
