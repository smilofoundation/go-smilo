package circuit

import (
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	nposeidon "github.com/consensys/gnark-crypto/ecc/bn254/fr/poseidon2"
)

var comp = nposeidon.NewCompressor(nposeidon.NewDefaultPermutation())

func compress(l, r fr.Element) fr.Element {
	var out fr.Element
	comp.CompressField(&out, &l, &r)
	return out
}
func hf(in ...fr.Element) fr.Element {
	var st fr.Element
	for _, x := range in {
		st = compress(st, x)
	}
	return st
}
func u(x uint64) fr.Element    { var e fr.Element; e.SetUint64(x); return e }
func bi(e fr.Element) *big.Int { var b big.Int; e.BigInt(&b); return &b }

func zeros(depth int) []fr.Element {
	z := make([]fr.Element, depth+1)
	for i := 0; i < depth; i++ {
		z[i+1] = compress(z[i], z[i])
	}
	return z
}

func path(leaf fr.Element, idx uint64, depth int) (root fr.Element, sib []fr.Element, bits []uint64) {
	z := zeros(depth)
	cur := leaf
	for i := 0; i < depth; i++ {
		b := (idx >> uint(i)) & 1
		bits = append(bits, b)
		sib = append(sib, z[i])
		if b == 1 {
			cur = compress(z[i], cur)
		} else {
			cur = compress(cur, z[i])
		}
	}
	return cur, sib, bits
}

// sparse is a Merkle tree of a depth with a few leaves, the other leaves being empty.
type sparse struct {
	depth  int
	levels []map[uint64]fr.Element
	z      []fr.Element
}

func newSparse(depth int, leaves map[uint64]fr.Element) *sparse {
	t := &sparse{depth: depth, z: zeros(depth)}
	cur := map[uint64]fr.Element{}
	for k, v := range leaves {
		cur[k] = v
	}
	t.levels = append(t.levels, cur)
	for l := 0; l < depth; l++ {
		next := map[uint64]fr.Element{}
		for k := range t.levels[l] {
			p := k >> 1
			if _, done := next[p]; done {
				continue
			}
			left, right := t.node(l, 2*p), t.node(l, 2*p+1)
			next[p] = compress(left, right)
		}
		t.levels = append(t.levels, next)
	}
	return t
}

func (t *sparse) node(level int, idx uint64) fr.Element {
	if v, ok := t.levels[level][idx]; ok {
		return v
	}
	return t.z[level]
}

func (t *sparse) root() fr.Element { return t.node(t.depth, 0) }

func (t *sparse) path(idx uint64) (sib []fr.Element, bits []uint64) {
	for l := 0; l < t.depth; l++ {
		sib = append(sib, t.node(l, (idx>>uint(l))^1))
		bits = append(bits, (idx>>uint(l))&1)
	}
	return
}

// opts describes one registration: the note, the verdicts of the chain, and what the holder claims. Everything which is not a cheat
// follows the rules of the document, so a case which the circuit refuses is refused for the one thing it changes.
type opts struct {
	bal          uint64 // 0 = 1_000_000
	t0, t1       uint64 // the terms of the two keys, 0 = 5 and 6
	empty0       bool   // slot 0 holds no key
	empty1       bool
	judgedCount  uint64    // 0 = 6
	reward, rate [2]uint64 // the verdicts of the slots (used for a judged slot); reward 0 and rate 0 of slot 0 = reward 10
	floor, fee   uint64    // 0 = 1000, 0
	newKh        uint64    // 0 = 9003
	newTerm      uint64    // 0 = 7
	bigBal       *big.Int  // a balance above 64 bits (a note of the wrong shape)

	// cheats
	wrongNf     bool
	forgeReward bool        // the circuit is given a reward which the verdict tree does not hold
	claimDelta  int64       // the new note claims this much more balance than the rules give
	carry       *[2]uint64  // the new note carries this key and term instead of the one the rules give
	evilQ       [2]int64    // the hint of slot i answers q+evilQ[i], r-evilQ[i]*10000 (a wrong division which still holds as an equation)
	evilEq      int64       // the hint of slot 0 answers q+evilEq and the true remainder (the equation of the division does not hold)
	zeroKey     bool        // the new key hash is zero (an empty slot)
	evilBigQ    bool        // the hint of slot 0 answers a huge quotient and a wrong remainder with the equation holding modulo p
	born        uint64      // the birth term of the note, 0 = 3
	bornBig     *big.Int    // a birth term which is not a term (a field element), for the cases of the range of born
	feeBig      *big.Int    // a fee above 64 bits (taken from the balance, the new note consistent)
	rewardBig   [2]*big.Int // a reward of the verdict leaf above 96 bits (the leaf, the tree and the new note consistent)

	// tweak changes the witness after it is built. A cheater who changes a public input builds the new note to match, so the cases
	// which use it call commitFor for the note they want.
	tweak    func(w *RegCircuit)
	negFee   bool // the fee is p-5000: the note would gain
	forgeAcc bool // the verdict root of slot 0 is not the one in the accumulator
}

// build makes the witness of a registration.
// facts are what the other circuits need from the note of a witness.
type facts struct {
	owner, nf, rho, nk fr.Element
	afterVerdicts      *big.Int // the balance after the verdicts of the judged slots, before the fee
	final              *big.Int // after the fee and the cheats of the case
}

func build(o opts) RegCircuit { a, _ := buildFacts(o); return a }

func buildFacts(o opts) (RegCircuit, facts) {
	var a RegCircuit
	bornV := uint64(3)
	if o.born != 0 {
		bornV = o.born
	}
	bornE := u(bornV)
	if o.bornBig != nil {
		bornE = frFromBig(o.bornBig)
	}
	nk, rho := u(111), u(222)
	owner := hf(u(DomOwner), nk)
	bal := o.bal
	if bal == 0 {
		bal = 1_000_000
	}
	t := [2]uint64{5, 6}
	if o.t0 != 0 {
		t[0] = o.t0
	}
	if o.t1 != 0 {
		t[1] = o.t1
	}
	kh := [2]fr.Element{u(9001), u(9002)}
	empty := [2]bool{o.empty0, o.empty1}
	for i := range kh {
		if empty[i] {
			kh[i], t[i] = u(0), 0
		}
	}
	jc := uint64(6)
	if o.judgedCount != 0 {
		jc = o.judgedCount
	}
	judged := [2]bool{}
	for i := range judged {
		judged[i] = !empty[i] && t[i] < jc
	}
	reward, rate := o.reward, o.rate
	rewardOf := func(i int) *big.Int {
		if o.rewardBig[i] != nil {
			return o.rewardBig[i]
		}
		return new(big.Int).SetUint64(reward[i])
	}
	if reward[0] == 0 && rate[0] == 0 && reward[1] == 0 && rate[1] == 0 {
		reward[0] = 10
	}

	// the verdict trees (one leaf each, at an index of their own) and the accumulator (a leaf for each judged slot, at its term)
	// (a list of a term holds the leaves of the judged keys of that term: two slots of the same term, which the circuit refuses by the
	// order of the slots, are two leaves of one list, so that no other rule refuses them)
	var vt [2]*sparse
	accLeaves := map[uint64]fr.Element{}
	for i := 0; i < 2; i++ {
		if !judged[i] {
			continue
		}
		leaves := map[uint64]fr.Element{}
		for j := 0; j < 2; j++ {
			if judged[j] && t[j] == t[i] {
				leaves[uint64(77+j)] = hf(u(DomVerdict), kh[j], frFromBig(rewardOf(j)), u(rate[j]))
			}
		}
		vt[i] = newSparse(DepthVerdict, leaves)
		accLeaves[t[i]] = vt[i].root()
	}
	acc := newSparse(DepthAcc, accLeaves)

	oldCommit := hf(u(DomNote), owner, rho, bigU(bal, o.bigBal), bornE, kh[0], u(t[0]), kh[1], u(t[1]))
	noteRoot, notePath, noteBits := path(oldCommit, 12345, DepthNote)
	domain := u(1337)
	nf := hf(u(DomNullif), nk, rho, domain)

	// the balance the rules give: the verdicts of the judged slots in order, then the fee
	cur := new(big.Int).SetUint64(bal)
	if o.bigBal != nil {
		cur = new(big.Int).Set(o.bigBal)
	}
	var qs, rs [2]*big.Int
	hintAnswers = map[string][2]*big.Int{}
	for i := 0; i < 2; i++ {
		qs[i], rs[i] = new(big.Int), new(big.Int)
		if !judged[i] {
			continue
		}
		prod := new(big.Int).Mul(cur, new(big.Int).SetUint64(rate[i]))
		qs[i].DivMod(prod, big.NewInt(10000), rs[i])
		used := new(big.Int).Add(qs[i], big.NewInt(o.evilQ[i]))
		if o.evilQ[i] != 0 {
			r := new(big.Int).Sub(rs[i], new(big.Int).Mul(big.NewInt(o.evilQ[i]), big.NewInt(10000)))
			r.Mod(r, fr.Modulus())
			hintAnswers[hintKey(cur, new(big.Int).SetUint64(rate[i]))] = [2]*big.Int{used, r}
		}
		if i == 0 && o.evilBigQ {
			// r' = r + 1, q' = (n - r') / 10000 modulo p: the equation holds in the field, q' is not a small number
			n := new(big.Int).Mul(cur, new(big.Int).SetUint64(rate[0]))
			r1 := new(big.Int).Add(rs[0], big.NewInt(1))
			q1 := new(big.Int).Sub(n, r1)
			q1.Mul(q1, new(big.Int).ModInverse(big.NewInt(10000), fr.Modulus()))
			q1.Mod(q1, fr.Modulus())
			used = q1
			hintAnswers[hintKey(cur, new(big.Int).SetUint64(rate[0]))] = [2]*big.Int{q1, r1}
		}
		if i == 0 && o.evilEq != 0 {
			used = new(big.Int).Add(qs[0], big.NewInt(o.evilEq))
			hintAnswers[hintKey(cur, new(big.Int).SetUint64(rate[0]))] = [2]*big.Int{used, rs[0]}
		}
		cur = new(big.Int).Sub(new(big.Int).Add(cur, rewardOf(i)), used)
	}
	cur.Mod(cur, fr.Modulus())
	afterVerdicts := new(big.Int).Set(cur)
	cur.Sub(cur, new(big.Int).SetUint64(o.fee))
	if o.feeBig != nil {
		cur.Sub(cur, o.feeBig)
	}
	if o.negFee {
		cur.Add(cur, big.NewInt(5000))
	}
	cur.Add(cur, big.NewInt(o.claimDelta))

	carryKh, carryT := u(0), uint64(0)
	switch {
	case o.carry != nil:
		carryKh, carryT = u(o.carry[0]), o.carry[1]
	default:
		for i := 1; i >= 0; i-- { // when both are unjudged (a cheat) the later key is the one carried
			if !empty[i] && !judged[i] {
				carryKh, carryT = kh[i], t[i]
				break
			}
		}
	}
	nkh, nt := uint64(9003), uint64(7)
	if o.newKh != 0 {
		nkh = o.newKh
	}
	if o.newTerm != 0 {
		nt = o.newTerm
	}
	if o.zeroKey {
		nkh = 0
	}
	rhoOut := hf(u(DomRho), nf, u(0))
	newCommit := hf(u(DomNote), owner, rhoOut, fr.Element(frFromBig(cur)), bornE, carryKh, u(carryT), u(nkh), u(nt))

	a.Nullifier = bi(nf)
	if o.wrongNf {
		a.Nullifier = 5
	}
	a.NoteRoot = bi(noteRoot)
	accRoot := acc.root()
	a.VerdictAcc = bi(accRoot)
	a.JudgedCount = jc
	a.Domain = bi(domain)
	a.SeatFloor = 1000
	if o.floor != 0 {
		a.SeatFloor = o.floor
	}
	a.Fee = o.fee
	if o.feeBig != nil {
		a.Fee = o.feeBig
	}
	a.Relayer = 0xabc
	if o.negFee {
		a.Fee = new(big.Int).Sub(fr.Modulus(), big.NewInt(5000))
	}
	a.NewKeyHash = nkh
	a.NewTerm = nt
	a.NewCommit = bi(newCommit)
	a.Nk, a.Rho, a.Born = bi(nk), bi(rho), bornE
	if o.bigBal != nil {
		a.Bal = o.bigBal
	} else {
		a.Bal = bal
	}
	a.Kh[0], a.Kh[1], a.T[0], a.T[1] = bi(kh[0]), bi(kh[1]), t[0], t[1]
	for i := 0; i < DepthNote; i++ {
		a.NotePath[i] = bi(notePath[i])
		a.NoteIdx[i] = noteBits[i]
	}
	for s := 0; s < 2; s++ {
		a.Reward[s], a.Rate[s] = 0, 0
		a.VerdictRoot[s] = 0
		for i := 0; i < DepthAcc; i++ {
			a.AccPath[s][i] = 0
		}
		for i := 0; i < DepthVerdict; i++ {
			a.VrPath[s][i] = 0
			a.VrIdx[s][i] = 0
		}
		if !judged[s] {
			continue
		}
		a.Reward[s], a.Rate[s] = rewardOf(s), rate[s]
		if o.forgeReward && s == 0 {
			a.Reward[s] = reward[s] + 999999
		}
		a.VerdictRoot[s] = bi(vt[s].root())
		sib, _ := acc.path(t[s])
		for i := 0; i < DepthAcc; i++ {
			a.AccPath[s][i] = bi(sib[i])
		}
		vsib, vbits := vt[s].path(uint64(77 + s))
		for i := 0; i < DepthVerdict; i++ {
			a.VrPath[s][i] = bi(vsib[i])
			a.VrIdx[s][i] = vbits[i]
		}
		if o.forgeAcc && s == 0 {
			a.VerdictRoot[s] = bi(u(31337))
		}
	}
	if o.tweak != nil {
		o.tweak(&a)
	}
	return a, facts{owner: owner, nf: nf, rho: rho, nk: nk, afterVerdicts: afterVerdicts, final: cur}
}

// commitFor is the new note of a registration of the default note (owner nk 111) with a nullifier nf, a balance and the carried and
// new keys.
func commitFor(nf fr.Element, bal, carryKh, carryT, newKh, newTerm uint64) *big.Int {
	owner := hf(u(DomOwner), u(111))
	rhoOut := hf(u(DomRho), nf, u(0))
	return bi(hf(u(DomNote), owner, rhoOut, u(bal), u(3), u(carryKh), u(carryT), u(newKh), u(newTerm)))
}

func bigU(v uint64, big *big.Int) fr.Element {
	if big != nil {
		return frFromBig(big)
	}
	return u(v)
}

func frFromBig(b *big.Int) fr.Element {
	var e fr.Element
	e.SetBigInt(b)
	return e
}

// DefaultWitness is the honest registration of the tests: slot 0 judged with a reward, slot 1 carried.
func DefaultWitness() RegCircuit { return build(opts{}) }
