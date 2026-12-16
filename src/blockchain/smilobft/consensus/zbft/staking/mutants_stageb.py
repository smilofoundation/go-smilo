#!/usr/bin/env python3
# Mutation check of the stage B settlement, report, rotation, names of a fork and missed reveals (docs/zbft-stage-b.md, parts b2 and c1): each mutant must compile and be killed by the tests
# of the staking package. Run from anywhere: python3 consensus/zbft/staking/mutants_stageb.py
import subprocess, shutil, sys, os
root = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../../../../.."))
d = root + "/src/blockchain/smilobft/consensus/zbft/staking/"
mutants = [
 ("settle_stageb.go", "Cmp(reserve) <= 0", "Cmp(reserve) < 0", "reward cap off by one"),
 ("settle_stageb.go", "rate = p.SilentBps", "rate = 0", "silent rate dropped"),
 ("settle_stageb.go", "_ = subCounter(db, cRewards, reserve)", "_ = reserve", "pool counter not reduced at the start"),
 ("settle_stageb.go", "if counter(db, cRewards).Cmp(reserve) < 0 {", "if false {", "unbacked reserve not refused"),
 ("settle_stageb.go", "have.Cmp(back) < 0", "false", "return not capped by Shielded"),
 ("settle_stageb.go", "addCounter(db, cRewards, back)", "_ = back", "reserve not returned to the counter"),
 ("settle_stageb.go", "_ = cnt.SubShielded(back)", "_ = back", "reserve not taken back from Shielded"),
 ("participation.go", "return ok && k.Term == p.TermOf(height)", "_, _ = k, ok; return true", "keys measured outside their term"),
 ("participation.go", "if signed(i) || !p.measuredAt(db, seal, height) {", "if signed(i) {", "measure ignores the term"),
 ("settle_stageb.go", "_ = cnt.AddShielded(reserve)", "_ = reserve", "Shielded not raised"),
 ("settle_stageb.go", "if height <= p.EvidenceEnd(term) {", "if height < p.EvidenceEnd(term) {", "window one block early"),
 ("settle_stageb.go", "i < SettleChunk && idx < n", "i < SettleChunk+1 && idx < n", "chunk too big"),
 ("settle_stageb.go", "setRewardPool(db, term+1, new(big.Int).Add(RewardPool(db, term+1), rest))", "_ = rest", "rest not carried"),
 ("settle_stageb.go", "last >= height {", "last > height {", "once per block off by one"),
 ("settle_stageb.go", "new(big.Int).Add(reserve, cnt.Shielded()).BitLen() > stageb.MaxBalanceBits", "false", "overflow guard removed"),
 ("settle_stageb.go", "slot(kEligible, hashOfU64(term), 0), common.Hash{})", "slot(kEligible, hashOfU64(term), 0), hashOfU64(1))", "eligible not cleared"),
 ("settle_stageb.go", "db.SetState(Address, slot(kSealUsed, s, 0), hashOfU64(2))", "_ = s", "seal not kept used"),
 ("settle_stageb.go", "if rate > bps {\n\t\t\trate = bps\n\t\t}", "", "rate cap removed"),
 ("settle_stageb.go", "reward.Set(unit)\n\t\t\tdone.Add(done, unit)", "reward.Set(unit)", "distributed not counted"),
 ("report_stageb.go", "counted > maxCorrelated-1", "counted > maxCorrelated", "correlation cap off by one"),
 ("report_stageb.go", "hashOfU64(rate+1)", "hashOfU64(rate)", "rate stored without the plus one"),
 ("report_stageb.go", "if rate > bps {\n\t\trate = bps\n\t}", "", "report rate cap removed"),
 ("report_stageb.go", "_ = subCounter(db, cRewards, paid)", "_ = paid", "report reward not taken from the counter"),
 ("report_stageb.go", "setRewardPool(db, key.Term, new(big.Int).Sub(RewardPool(db, key.Term), paid))", "_ = paid", "report reward not taken from the pool"),
 ("report_stageb.go", "if Guilty(db, e.Seal) {", "if false {", "double report allowed"),
 ("report_stageb.go", "pool.Cmp(paid) < 0", "pool.Cmp(paid) > 0", "reward not capped by the pool"),
 # part c1: the rotation, the names of a fork, the missed reveals
 ("rotation_stageb.go", "r < params.StageBMinCommittee", "r < 3", "least committee of three"),
 ("rotation_stageb.go", "10000*r >= bps*l", "10000*r > bps*l", "threshold strict"),
 ("rotation_stageb.go", "10000*r >= bps*l", "10000*r >= bps*l+1", "threshold one over"),
 ("rotation_stageb.go", "r >= 1<<40 || l >= 1<<40", "false", "no overflow guard"),
 ("rotation_stageb.go", "if RotationOf(db, term) != RotationUndecided {", "if false {", "decided again"),
 ("rotation_stageb.go", "RegistrationWindow(db, p, term, height+1) == nil", "RegistrationWindow(db, p, term, height) == nil", "decided a block late"),
 ("rotation_stageb.go", "RegistrationWindow(db, p, term, height+1) == nil", "RegistrationWindow(db, p, term, height+2) == nil", "decided a block early"),
 ("rotation_stageb.go", "p.StageBConfig.RotationBpsOrDefault()", "uint64(5000)", "rotation-bps ignored"),
 ("rotation_stageb.go", "\tsetRotation(db, term, RotationAccepted)\n\treturn nil", "\treturn nil", "a fork does not accept the rotation"),
 ("rotation_stageb.go", "known.Term != term || ", "", "a key of another term is named"),
 ("rotation_stageb.go", "string(known.BLS) != string(k.BLS)", "false", "a registered key with another BLS key is named"),
 ("rotation_stageb.go", "for i, n := uint64(0), NamedCount(db, term); i < n; i++ {", "for i, n := uint64(0), uint64(0); i < n; i++ {", "an earlier fork list is kept"),
 ("rotation_stageb.go", "db.SetState(Address, slot(kNamedCount, common.Hash{}, term), common.Hash{})", "_ = n", "names not cleared with the settlement"),
 ("rotation_stageb.go", "if n == 0 {\n\t\treturn TermKeys(db, term)\n\t}", "if false {\n\t\treturn TermKeys(db, term)\n\t}", "no names, no committee"),
 ("rotation_stageb.go", "if seen[k.Seal] || bls[string(k.BLS)] ||", "if false ||", "duplicate named keys"),
 ("rotation_stageb.go", "if n := len(keys); n != 1 && n < params.StageBMinCommittee {", "if n := len(keys); n < 0 {", "a fork of two keys"),
 ("settle_stageb.go", "} else if named > 0 && !IsNamed(db, seal, term) {", "} else if named < 0 {", "unnamed keys are judged"),
 ("settle_stageb.go", "rate = addRate(rate, miss, p.SlashRevealBps)", "_ = miss", "missed reveals not in the rate"),
 ("settle_stageb.go", "db.SetState(Address, slot(kMissTotal, s, 0), common.Hash{})", "_ = s", "missed count kept after the record"),
 ("settle_stageb.go", "if misses > (bps-rate)/each+1 {", "if false {", "missed reveals overflow"),
 ("settle_stageb.go", "if r := rate + misses*each; r < bps {", "if r := rate + misses*each; true {", "rate cap edge"),
 ("beacon.go", "hashOfU64(MissedInTerm(db, members[i].Seal)+1)", "hashOfU64(1)", "missed in the term not summed"),
]
survivors = []
for f, old, new, name in mutants:
    path = d + f
    src = open(path).read()
    if old not in src:
        print("MISSING", name); survivors.append(name + " (pattern missing)"); continue
    shutil.copy(path, path + ".orig")
    try:
        open(path, "w").write(src.replace(old, new, 1))
        b = subprocess.run(["go", "vet", "./src/blockchain/smilobft/consensus/zbft/staking/"], cwd=root, capture_output=True, text=True)
        if b.returncode != 0:
            print("DOES NOT COMPILE", name, b.stderr[-200:]); survivors.append(name + " (does not compile)"); continue
        t = subprocess.run(["go", "test", "-count=1", "-run", "StageB|ReportEquivocationB|Rotation|NameKeys|Neutral|AddRate|MissedReveals", "./src/blockchain/smilobft/consensus/zbft/staking/"], cwd=root, capture_output=True, text=True)
        killed = t.returncode != 0
        print("killed " if killed else "SURVIVED", name)
        if not killed: survivors.append(name)
    finally:
        shutil.move(path + ".orig", path)
print("survivors:", survivors)
sys.exit(1 if survivors else 0)
