#!/bin/bash
# usage: ciwait.sh <pr> <out>
PR=$1; OUT=$2
while true; do
  J=$(gh pr view $PR --json headRefOid,mergeStateStatus,statusCheckRollup 2>/dev/null) || { sleep 60; continue; }
  PEND=$(echo "$J" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(sum(1 for c in d["statusCheckRollup"] if c.get("status")!="COMPLETED"))')
  if [ "$PEND" = "0" ]; then
    echo "$J" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d["headRefOid"]); print(d["mergeStateStatus"]); [print(c.get("name"), c.get("conclusion")) for c in d["statusCheckRollup"]]' > $OUT
    exit 0
  fi
  sleep 120
done
