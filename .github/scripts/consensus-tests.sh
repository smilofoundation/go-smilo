#!/usr/bin/env bash
# Runs consensus tests one at a time, each in its own process: every test starts a
# whole network, and they are not reliable together in one.
#
# usage: consensus-tests.sh <test> <include regexp> [exclude regexp]
set -euo pipefail

dir=./src/blockchain/smilobft/consensus/$1
include=$2
exclude=${3:-^$}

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
		# The tail shows the end of a long run only. What a node did about its peers,
		# syncing and the committee before it is what explains a node which fell behind.
		echo "--- peers, syncing and the committee (first 60 lines):"
		grep -aE 'newly authorized peer|Adding p2p peer|Removing p2p peer|Disconnecting|dropping peer|part of the consensus committee|Network syncing|Synchronisation|Imported new chain segment.*blocks[^=]{0,12}=[0-9]{2,}' "$work/$t.log" | head -n 60 || true
		echo "--- end of the log:"
		tail -n 100 "$work/$t.log"
		echo "::endgroup::"
	fi
done

if [ ${#failed[@]} -ne 0 ]; then
	echo "failed: ${failed[*]}"
	exit 1
fi
