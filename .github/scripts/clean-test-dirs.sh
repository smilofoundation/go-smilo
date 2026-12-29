#!/usr/bin/env bash
# Removes the directories /tmp/tm* which the end to end tests (consensus/e2e) leave behind: a test which fails keeps its
# node and blackbox logs there, and a run which is killed leaves its directory and sometimes its processes. They were
# 954 directories and tens of GB once, and four geth of a killed run lived for two days.
#
# usage: clean-test-dirs.sh <baseline-file>     or     clean-test-dirs.sh --all
#   baseline-file   a list written by `ls -d /tmp/tm* > baseline-file` before your run: only directories which are not in it
#                   are removed, so the directories of another run on the machine (another session of the same user) stay.
#   --all           every directory which fits the rules below; only on a machine where nothing else runs tests.
# A directory is removed only if it is owned by you, was last changed more than 10 minutes ago, and no process has its
# path in its command line or its working directory (a run which is alive keeps its directory).
# A process whose path is the directory (geth, blackbox of a killed run) is NOT killed here: it is listed, and you stop it
# by its pid (never by pattern). Run `ps -eo pid,etime,args | grep /tmp/tm` to see them.
set -u
base=${1:-}
if [ -z "$base" ]; then
	echo "usage: $0 <baseline-file> | --all" >&2
	exit 2
fi
[ "$base" = "--all" ] && base=""
if [ -n "$base" ] && [ ! -f "$base" ]; then
	echo "clean-test-dirs: no baseline file $base" >&2
	exit 2
fi
removed=0
for d in /tmp/tm*; do
	[ -d "$d" ] || continue
	[ -O "$d" ] || continue
	if [ -n "$base" ] && grep -qx "$d" "$base" 2>/dev/null; then
		continue
	fi
	if [ -n "$(find "$d" -maxdepth 0 -mmin -10 2>/dev/null)" ]; then
		continue
	fi
	if ps -eo args | grep -F -- "$d/" | grep -qv grep; then
		echo "clean-test-dirs: $d has a live process, left alone:"
		ps -eo pid,etime,args | grep -F -- "$d/" | grep -v grep | cut -c1-160
		continue
	fi
	if ls -l /proc/[0-9]*/cwd 2>/dev/null | grep -qF -- "$d"; then
		echo "clean-test-dirs: $d is the working directory of a process, left alone"
		continue
	fi
	rm -rf -- "$d" && removed=$((removed + 1))
done
echo "clean-test-dirs: removed $removed directories"
