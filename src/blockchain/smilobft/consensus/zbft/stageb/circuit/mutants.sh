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
# A mutant must still compile (go vet), or it would be "killed" by the compiler and show nothing: a line is not removed, its
# check is made a no-op (api.AssertIsEqual( or api.ToBinary( becomes api.Add(, which has the same arguments and builds a wire which
# nothing uses). A mutant which does not build is reported WRONG.
#
# mut <KILL|KEPT> <name> <line pattern> [nth]: the nth (0 based) line which contains the pattern is neutered
# sub <KILL|KEPT> <name> <old> <new>: the first occurrence of old is replaced by new
run() {
	want=$1; name=$2
	if ! go vet . >/dev/null 2>&1; then echo "WRONG does not build: $name"; bad=1; return; fi
	if GOFLAGS=-mod=mod GOPROXY=off go test -count=1 . >/dev/null 2>&1; then got=KEPT; else got=KILL; fi
	if [ "$got" = "$want" ]; then echo "ok    $want $name"; else echo "WRONG $got (wanted $want) $name"; bad=1; fi
}
mut() {
	want=$1; name=$2; pat=$3; nth=${4:-0}
	cp "$good" circuit.go
	python3 - "$pat" "$nth" <<'PY'
import sys
pat, nth = sys.argv[1], int(sys.argv[2])
lines = open('circuit.go').read().split('\n')
idx = [i for i, l in enumerate(lines) if pat in l]
i = idx[nth]
for fn in ('api.AssertIsEqual(', 'api.ToBinary('):
    if fn in lines[i]:
        lines[i] = lines[i].replace(fn, 'api.Add(', 1)
        break
else:
    raise SystemExit('no check on the line: ' + lines[i])
open('circuit.go', 'w').write('\n'.join(lines))
PY
	run "$want" "$name"
}
sub() {
	want=$1; name=$2; old=$3; new=$4
	cp "$good" circuit.go
	python3 - "$old" "$new" <<'PY'
import sys
old, new = sys.argv[1:3]
s = open('circuit.go').read()
assert old in s, old
open('circuit.go', 'w').write(s.replace(old, new, 1))
PY
	run "$want" "$name"
}
# the baseline: the cases pass on the circuit as it is
if ! GOFLAGS=-mod=mod GOPROXY=off go test -count=1 . >/dev/null 2>&1; then echo "the tests fail without a mutant"; exit 1; fi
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
mut KEPT "relayer hash is not zero (the hash itself binds the input)" "api.AssertIsEqual(api.IsZero(bind), 0)"
sub KILL "relayer binding: the hash does not use the relayer" "c.h(DomBind, cir.Relayer, cir.Nullifier)" "c.h(DomBind, cir.Nullifier, cir.Nullifier)"
sub KILL "slot order not strict" "c.leq(api.Add(cir.T[0], 1), cir.T[1])" "c.leq(cir.T[0], cir.T[1])"
exit $bad
