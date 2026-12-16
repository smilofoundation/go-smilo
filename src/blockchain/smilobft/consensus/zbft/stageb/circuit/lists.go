package circuit

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
)

// WriteVerdictLists writes a golden of the verdict lists: for three terms the records (key hash, reward, rate) of their keys, the root of
// the verdict tree of each term and the root of the accumulator over the three roots, all built with the trees and the leaf hash of the
// circuits. The node (stageb/verdicts_test.go) builds the same lists with what the chain's settlement uses and must get the same roots:
// that is what ties the lists the chain writes to the lists the circuits read.
func WriteVerdictLists(path string) {
	type rec struct {
		KeyHash string
		Reward  string // decimal
		Rate    uint64
	}
	type list struct {
		Records []rec
		Root    string
	}
	var out struct {
		Terms []list
		Acc   string
	}
	hx := func(b *big.Int) string { e := frFromBig(b); x := e.Bytes(); return hex.EncodeToString(x[:]) }
	max96 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(1))
	counts := []int{1, 5, 0}
	accLeaves := map[uint64]fr.Element{}
	for term, n := range counts {
		leaves := map[uint64]fr.Element{}
		var l list
		for i := 0; i < n; i++ {
			kh := u(uint64(1000*(term+1) + i))
			reward := new(big.Int).SetUint64(uint64(250 * i))
			rate := uint64(1000 * (i % 11))
			if term == 1 && i == 4 {
				reward, rate = max96, 10000
			}
			leaves[uint64(i)] = hf(u(DomVerdict), kh, frFromBig(reward), u(rate))
			l.Records = append(l.Records, rec{hx(bi(kh)), reward.String(), rate})
		}
		root := newSparse(DepthVerdict, leaves).root()
		l.Root = hx(bi(root))
		accLeaves[uint64(term)] = root
		out.Terms = append(out.Terms, l)
	}
	out.Acc = hx(bi(newSparse(DepthAcc, accLeaves).root()))
	raw, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		panic(err)
	}
}
