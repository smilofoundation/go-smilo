#!/usr/bin/env python3
"""Apply one upstream Autonity commit to the go-smilo working tree.

usage: python3 -I .github/scripts/replay-upstream.py <upstream clone> <commit>

For every file the commit changes, a three-way merge is done with the file before
the commit as base, the file after it as theirs, and ours from the working tree.
Upstream paths and import paths are mapped to the ones of go-smilo. Conflicts are
left in the files as markers and listed. See docs/runbooks/autonity-release.md.

Run it from the root of go-smilo. The upstream clone is only read.
"""
import glob
import os
import re
import subprocess
import sys
import tempfile

SM = "src/blockchain/smilobft/"
# upstream packages which go-smilo takes from the vendored go-ethereum
VENDORED = ("common", "crypto", "log", "rlp", "event", "metrics")
# upstream parts which go-smilo does not have
SKIP = re.compile(
    r"^(vendor/|docker_e2e_test/|e2e_test/|nodejsconsole/|\.github/|helloworld/|tests/testdata$|Makefile$|README|readme)"
    r"|node_modules|bindata\.go$"
)


def contract_dir():
    """The Autonity contract package of the newest contract version."""
    found = sorted(glob.glob(SM + "contracts/autonity_tendermint_[0-9]*"))
    if not found:
        sys.exit("no contract package found, run this from the root of go-smilo")
    return found[-1] + "/"


def our_path(path, contract):
    if path.split("/")[0] in VENDORED:
        return "vendor/github.com/ethereum/go-ethereum/" + path
    for prefix, target in (
        ("contracts/autonity/contract/", contract + "contract/"),
        ("autonity/solidity/", contract + "contract/"),
        ("contracts/autonity/", contract),
        ("autonity/", contract),
        ("cmd/autonity/", SM + "cmd/geth/"),
        ("common/acdefault/", SM + "cmn/acdefault/"),
    ):
        if path.startswith(prefix):
            return target + path[len(prefix):]
    return SM + path


def rewrite_imports(data, path, contract):
    if data is None or not path.endswith(".go"):
        return data
    package = os.path.basename(contract.rstrip("/"))

    def repl(match):
        rest = match.group(1)
        if rest.split("/")[0] in VENDORED:
            return '"github.com/ethereum/go-ethereum/' + rest + '"'
        if rest in ("autonity", "contracts/autonity"):
            rest = "contracts/" + package
        elif rest == "common/acdefault":
            rest = "cmn/acdefault"
        return '"go-smilo/' + SM + rest + '"'

    text = data.decode("utf-8", "surrogateescape")
    text = re.sub(r'"github\.com/(?:clearmatics/autonity|autonity/autonity|ethereum/go-ethereum)/([^"]+)"', repl, text)
    return text.encode("utf-8", "surrogateescape")


def write(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data)


def three_way(ours, base, theirs):
    with tempfile.TemporaryDirectory() as directory:
        for name, content in (("ours", ours), ("base", base), ("theirs", theirs)):
            write(os.path.join(directory, name), content)
        done = subprocess.run(
            ["git", "merge-file", "-p", "--diff3", "-L", "ours", "-L", "base", "-L", "theirs", "ours", "base", "theirs"],
            cwd=directory, capture_output=True)
    if done.returncode < 0 or done.returncode > 127:
        raise RuntimeError(done.stderr.decode(errors="replace"))
    return done.stdout


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    upstream, commit = sys.argv[1:]
    contract = contract_dir()

    def blob(rev, path):
        done = subprocess.run(["git", "show", f"{rev}:{path}"], cwd=upstream, capture_output=True)
        return done.stdout if done.returncode == 0 else None

    changes = subprocess.run(
        ["git", "diff", "-M", "--name-status", f"{commit}^1", commit],
        cwd=upstream, check=True, capture_output=True).stdout.decode()

    for line in changes.splitlines():
        parts = line.split("\t")
        status, source, target = parts[0][0], parts[1], parts[-1]
        if SKIP.search(target):
            print(f"skipped    {target}")
            continue
        old, new = our_path(source, contract), our_path(target, contract)
        current = old if os.path.exists(old) else new

        if status == "D":
            if os.path.exists(old):
                os.remove(old)
                print(f"deleted    {old}")
            continue

        base = rewrite_imports(blob(f"{commit}^1", source), source, contract)
        theirs = rewrite_imports(blob(commit, target), target, contract)
        if not os.path.exists(current):
            if status == "A":
                write(new, theirs)
                print(f"new        {new}")
            else:
                print(f"ABSENT     {new} (upstream changed it, go-smilo does not have it)")
            continue
        with open(current, "rb") as f:
            ours = f.read()
        if ours == theirs and current == new:
            print(f"same       {new}")
            continue
        if status == "A" or base is None:
            print(f"BOTH-ADDED {new} (merge by hand)")
            continue

        merged = three_way(ours, base, theirs)
        write(new, merged)
        if current != new:
            os.remove(current)
        conflicts = merged.count(b"\n<<<<<<< ")
        print(f"{'CONFLICT ' + str(conflicts) if conflicts else 'merged'}\t {new}")


if __name__ == "__main__":
    main()
