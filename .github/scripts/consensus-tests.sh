#!/usr/bin/env bash
# Runs consensus tests one at a time, each in its own process: every test starts a
# whole network, and they are not reliable together in one.
#
# usage: consensus-tests.sh <test|test_legacy> <include regexp> [exclude regexp]
set -euo pipefail

dir=./src/blockchain/smilobft/consensus/$1
include=$2
exclude=${3:-^$}
export CONSENSUS_TEST_MODE=tendermint CONSENSUS_TEST_MODE_LEGACY=tendermint

work=$(mktemp -d)
go test -c -o "$work/consensus.test" "$dir"
cd "$dir"

tests=$("$work/consensus.test" -test.list . | grep -E "$include" | grep -Ev "$exclude" || true)
if [ -z "$tests" ]; then
	echo "no test matches '$include'"
	exit 1
fi

failed=()
for t in $tests; do
	started=$SECONDS
	if "$work/consensus.test" -test.run "^$t\$" -test.timeout 40m -test.count=1 -test.v >"$work/$t.log" 2>&1; then
		echo "ok   $t ($((SECONDS - started))s)"
	else
		failed+=("$t")
		echo "FAIL $t ($((SECONDS - started))s)"
		echo "::group::$t log"
		grep -aE '_test\.go:[0-9]+:|--- FAIL|^panic:' "$work/$t.log" | head -n 40 || true
		# A test which hung ends in the stack of every goroutine, far more than the
		# tail below keeps: show those which are in consensus or miner code.
		if grep -aq '^panic: test timed out' "$work/$t.log"; then
			echo "--- goroutines in the consensus and miner code:"
			awk 'BEGIN { RS = ""; ORS = "\n\n" } /(^|\n)goroutine [0-9]+ / && /smilobft\/(consensus\/[a-z]+\/|miner\/)/' "$work/$t.log" | head -n 1500 || true
			echo "--- end of the log:"
		fi
		tail -n 100 "$work/$t.log"
		echo "::endgroup::"
	fi
done

if [ ${#failed[@]} -ne 0 ]; then
	echo "failed: ${failed[*]}"
	exit 1
fi
