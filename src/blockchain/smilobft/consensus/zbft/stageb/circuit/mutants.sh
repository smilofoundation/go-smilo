#!/bin/sh
# Mutation test of the register circuit: takes out one constraint of circuit.go at a time and runs the tests. Every mutant must be
# killed (the tests fail) except the ones listed as KEPT, which the tests do not need (see the README). Run in this directory:
#   sh mutants.sh
set -u
cd "$(dirname "$0")"
good=$(mktemp)
cp circuit.go "$good"
trap 'cp "$good" circuit.go; rm -f "$good"' EXIT
bad=0
# mut <KILL|KEPT> <name> <line pattern> [nth]: the nth (0 based) line which contains the pattern is replaced by a no-op
mut() {
	want=$1; name=$2; pat=$3; nth=${4:-0}
	cp "$good" circuit.go
	python3 - "$pat" "$nth" <<'PY'
import re, sys
pat, nth = sys.argv[1], int(sys.argv[2])
lines = open('circuit.go').read().split('\n')
idx = [i for i, l in enumerate(lines) if pat in l]
i = idx[nth]
lines[i] = re.match(r'\s*', lines[i]).group(0) + '_ = api'
open('circuit.go', 'w').write('\n'.join(lines))
PY
	if GOFLAGS=-mod=mod GOPROXY=off go test -count=1 . >/dev/null 2>&1; then got=KEPT; else got=KILL; fi
	if [ "$got" = "$want" ]; then echo "ok    $want $name"; else echo "WRONG $got (wanted $want) $name"; bad=1; fi
}
mut KILL "note membership" "api.AssertIsEqual(c.merkle(oldCommit"
mut KILL "nullifier derivation" "api.AssertIsEqual(c.h(DomNullif"
mut KILL "balance 96 bits (note)" "api.ToBinary(bal, 96)" 0
mut KILL "accumulator inclusion" "api.AssertIsEqual(api.Mul(judged[i], api.Sub(accRoot"
mut KILL "verdict leaf inclusion" "api.AssertIsEqual(api.Mul(judged[i], api.Sub(vr"
mut KILL "rate <= 10000" "api.AssertIsEqual(c.leq(cir.Rate[i], 10000), 1)"
mut KILL "division equation" "api.AssertIsEqual(api.Mul(bal, cir.Rate[i])"
mut KILL "remainder 14 bits" "api.ToBinary(r, 14)"
mut KILL "remainder < 10000" "api.AssertIsEqual(c.leq(api.Add(r, 1), 10000), 1)"
mut KEPT "quotient 96 bits" "api.ToBinary(q, 96)"
mut KEPT "balance 97 bits" "api.ToBinary(bal, 97)"
mut KILL "at most one unjudged key" "api.AssertIsEqual(api.Mul(un0, un1), 0)"
mut KILL "slot order" "api.AssertIsEqual(api.Mul(both"
mut KILL "fee 64 bits" "api.ToBinary(cir.Fee, 64)"
mut KEPT "balance 96 bits (after the fee)" "api.ToBinary(bal, 96)" 1
mut KILL "seat floor" "api.AssertIsEqual(c.leqN(cir.SeatFloor"
mut KILL "new key not zero" "api.AssertIsEqual(api.IsZero(cir.NewKeyHash), 0)"
mut KILL "new key not the carried one" "api.AssertIsEqual(api.IsZero(api.Sub(cir.NewKeyHash, carryKh)), 0)"
mut KILL "new term 16 bits" "api.ToBinary(cir.NewTerm, 16)"
mut KILL "new term above slot 0" "api.AssertIsEqual(c.leq(api.Add(cir.T[0], 1), cir.NewTerm), 1)"
mut KILL "new term above slot 1" "api.AssertIsEqual(c.leq(api.Add(cir.T[1], 1), cir.NewTerm), 1)"
mut KILL "new commitment" "cir.Born, carryKh, carryT, cir.NewKeyHash, cir.NewTerm), cir.NewCommit)"
mut KILL "relayer binding" "api.AssertIsEqual(api.IsZero(bind), 0)"
exit $bad
