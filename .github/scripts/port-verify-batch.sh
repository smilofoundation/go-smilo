#!/bin/bash
# usage: verify-batch.sh <worktree> <tag>   (logs in /tmp/<tag>-*.log, summary in /tmp/<tag>-summary.txt)
WT=$1; T=$2
cd "$WT" || exit 1
S=/tmp/$T-summary.txt; : > $S
note() { echo "$(date +%H:%M) $*" | tee -a $S; }
git fetch -q origin && git merge -q origin/master -m "Merge remote-tracking branch 'origin/master' into $(git branch --show-current)" >>/tmp/$T-merge.log 2>&1 && note "merged master: $(git log --oneline -1)" || { note "MERGE FAILED"; exit 1; }
go build ./src/blockchain/smilobft/... >/tmp/$T-build.log 2>&1 && note "build ok" || { note "BUILD FAILED"; exit 1; }
rtk proxy go test -timeout 90m $(go list ./src/blockchain/smilobft/... | grep -v '/consensus/test$') >/tmp/$T-unit.log 2>&1
note "unit: $(grep -c '^ok' /tmp/$T-unit.log) packages ok; failures: $(grep -c '^--- FAIL\|^FAIL' /tmp/$T-unit.log)"
make test-e2e >/tmp/$T-e2e.log 2>&1 && note "e2e ok" || note "e2e FAILED (see /tmp/$T-e2e.log)"
make regression-geth >/dev/null 2>&1
cp -r /opt/gocode/src/go-smilo/src/blockchain/regression src/blockchain/regression
timeout 3000 go vet -mod=mod -modfile=build/regression.mod ./src/blockchain/regression/functional/ ./src/blockchain/regression/smilo/functional/ ./src/blockchain/regression/tendermint/functional/ >/tmp/$T-regvet.log 2>&1 && note "regression specs compile" || note "regression specs vet FAILED (see /tmp/$T-regvet.log)"
rm -rf src/blockchain/regression build/geth-vendored; git checkout -- build/regression.mod build/regression.sum 2>/dev/null
run() { # name regex skip
  note "consensus group $1 start"
  .github/scripts/consensus-tests.sh test "$2" "${3:-^\$}" >/tmp/$T-cons-$1.log 2>&1 && note "consensus group $1: ALL OK ($(grep -c '^ok ' /tmp/$T-cons-$1.log) tests)" || note "consensus group $1: FAILURES: $(grep '^FAIL ' /tmp/$T-cons-$1.log | tr '\n' ' ')"
}
run contract '^Test(DynamicRpcs|AC|UpgradeMechanism|RewardDistribution)'
run topology 'Topology'
run auto-mining '^TestAutoMining'
run start-stop '^TestTendermintStartStop'
run byzantine-and-slow '^TestTendermint(OneMalicious|SlowConnections|StopUpToFNodes)'
run base '.' '^Test(DynamicRpcs|AC|UpgradeMechanism|RewardDistribution|AutoMining|TendermintStartStop|TendermintOneMalicious|TendermintSlowConnections|TendermintStopUpToFNodes)|Topology'
note "DONE"
