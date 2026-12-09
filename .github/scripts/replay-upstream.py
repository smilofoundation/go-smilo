#!/usr/bin/env python3
"""Apply upstream changes to the go-smilo working tree.

usage: python3 -I .github/scripts/replay-upstream.py [-n] [-o REGEX] <upstream clone> <commit>
       python3 -I .github/scripts/replay-upstream.py [-n] [-o REGEX] <upstream clone> <from>..<to>

-o REGEX only takes the upstream paths which match (re.search on the path before or after the
change). Use it to port one area of a long range, such as `-o '^consensus/tendermint/'`.

One Autonity commit, or a range such as two go-ethereum releases. For every file
the change touches, a three-way merge is done with the file before it as base,
the file after it as theirs, and ours from the working tree. Upstream paths and
import paths are mapped to the ones of go-smilo. Conflicts are left in the files
as markers and listed. -n writes nothing. See docs/runbooks/.

For a range, upstream's build and repository files are left out, and so are the
packages which go-smilo takes from the vendored go-ethereum: check that the
vendored version already contains those changes.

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
# of a go-ethereum release: how upstream is built and run, not the node
SKIP_RANGE = re.compile(
    r"^(build/|\.|go\.(mod|sum)$|appveyor\.yml|circle\.yml|Dockerfile|COPYING|SECURITY|AUTHORS|fuzzbuzz|interfaces\.go$)"
)


# packages upstream keeps under common/ which go-smilo keeps in its own cmn/
CMN = ("acdefault", "graph", "keygenerator", "ratelimit", "etherutils", "fixsizecache")


def is_cmn(path):
    parts = path.split("/")
    return len(parts) >= 2 and parts[0] == "common" and parts[1] in CMN


# packages under the vendored ones which go-smilo has of its own (BLS, Autonity's crypto helpers)
OURS_UNDER_VENDORED = ("crypto/blst", "crypto/autcrypto", "crypto/kzg4844")


def is_ours_under_vendored(path):
    return any(path == p or path.startswith(p + "/") for p in OURS_UNDER_VENDORED)


def contract_dir():
    """The Autonity contract package of the newest contract version."""
    found = sorted(glob.glob(SM + "contracts/autonity_tendermint_[0-9]*"))
    if not found:
        sys.exit("no contract package found, run this from the root of go-smilo")
    return found[-1] + "/"


def our_path(path, contract):
    # cmn is not a copy of common: changes to common belong to the vendored package
    if is_ours_under_vendored(path):
        return SM + path
    if path.split("/")[0] in VENDORED and not is_cmn(path):
        return "vendor/github.com/ethereum/go-ethereum/" + path
    for prefix, target in (
        ("contracts/autonity/contract/", contract + "contract/"),
        ("autonity/solidity/", contract + "contract/"),
        ("contracts/autonity/", contract),
        ("autonity/", contract),
        ("cmd/autonity/", SM + "cmd/geth/"),
        ("common/acdefault/", SM + "cmn/acdefault/"),
        ("common/graph/", SM + "cmn/graph/"),
        ("common/keygenerator/", SM + "cmn/keygenerator/"),
        ("common/ratelimit/", SM + "cmn/ratelimit/"),
        ("common/etherutils/", SM + "cmn/etherutils/"),
        ("common/fixsizecache/", SM + "cmn/fixsizecache/"),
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
        if rest.split("/")[0] in VENDORED and not is_cmn(rest) and not is_ours_under_vendored(rest):
            return '"github.com/ethereum/go-ethereum/' + rest + '"'
        if rest in ("autonity", "contracts/autonity"):
            rest = "contracts/" + package
        elif rest.startswith("autonity/"):
            # a package of the Autonity contract package (autonity/bindings since 1.1.1)
            rest = "contracts/" + package + "/" + rest[len("autonity/"):]
        elif is_cmn(rest):
            rest = "cmn/" + rest[len("common/"):]
        return '"go-smilo/' + SM + rest + '"'

    text = data.decode("utf-8", "surrogateescape")
    # the package of the Autonity contract is called `autonity` upstream, ours `<package>`: keep the name
    text = re.sub(r'^(\s*)"github\.com/(?:clearmatics/autonity|autonity/autonity)/(?:contracts/)?autonity"$',
                  lambda mt: mt.group(1) + 'autonity "go-smilo/' + SM + 'contracts/' + package + '"', text, flags=re.M)
    text = re.sub(r'"github\.com/(?:clearmatics/autonity|autonity/autonity|ethereum/go-ethereum)/([^"]+)"', repl, text)
    # the root package (interfaces.go): `ethereum "github.com/autonity/autonity"`
    text = re.sub(r'"github\.com/(?:clearmatics/autonity|autonity/autonity|ethereum/go-ethereum)"', '"go-smilo/' + SM.rstrip("/") + '"', text)
    # helpers which upstream added to its copy of common: go-smilo has them in cmn
    text, n = re.subn(r"\bcommon\.(VoteCap|QuorumCap|Contribution|Max|Pow2|Big4|Big5|NilValue)\b", r"cmn.\1", text)
    cmn_import = '"go-smilo/' + SM + 'cmn"'
    if n and cmn_import not in text:
        text = text.replace("import (", "import (\n\t" + cmn_import, 1)
    return text.encode("utf-8", "surrogateescape")


def write(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "wb") as f:
        f.write(data)


class BinaryBothChanged(Exception):
    pass


def three_way(ours, base, theirs):
    # A side which did not change the file gives the other side. A binary file which both
    # changed cannot be merged: the caller reports it and leaves it for a decision by hand.
    if ours == theirs or theirs == base:
        return ours
    if ours == base:
        return theirs
    if b"\0" in ours or b"\0" in base or b"\0" in theirs:
        raise BinaryBothChanged()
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
    args = sys.argv[1:]
    dry = False
    only = None
    while args[:1] in (["-n"], ["-o"]):
        if args[0] == "-n":
            dry = True
            args = args[1:]
        else:
            if len(args) < 2:
                sys.exit(__doc__)
            only = re.compile(args[1])
            args = args[2:]
    if len(args) != 2:
        sys.exit(__doc__)
    upstream, commit = args
    ranged = ".." in commit
    before, after = commit.split("..") if ranged else (f"{commit}^1", commit)
    contract = contract_dir()

    def blob(rev, path):
        done = subprocess.run(["git", "show", f"{rev}:{path}"], cwd=upstream, capture_output=True)
        return done.stdout if done.returncode == 0 else None

    changes = subprocess.run(
        ["git", "diff", "-M", "--name-status", before, after],
        cwd=upstream, check=True, capture_output=True).stdout.decode()

    for line in changes.splitlines():
        parts = line.split("\t")
        status, source, target = parts[0][0], parts[1], parts[-1]
        if only and not (only.search(source) or only.search(target)):
            continue
        if SKIP.search(target) or ranged and SKIP_RANGE.search(target):
            print(f"skipped    {target}")
            continue
        old, new = our_path(source, contract), our_path(target, contract)
        if ranged and new.startswith("vendor/"):
            print(f"vendored   {new}")
            continue
        current = old if os.path.exists(old) else new

        if status == "D":
            if os.path.exists(old):
                with open(old, "rb") as f:
                    changed = f.read() != rewrite_imports(blob(before, source), source, contract)
                if changed:
                    print(f"KEPT       {old} (upstream deleted it, ours differs)")
                    continue
                if not dry:
                    os.remove(old)
                print(f"deleted    {old}")
            continue

        base = rewrite_imports(blob(before, source), source, contract)
        theirs = rewrite_imports(blob(after, target), target, contract)
        if not os.path.exists(current):
            if status == "A":
                if not dry:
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

        try:
            merged = three_way(ours, base, theirs)
        except BinaryBothChanged:
            print(f"BINARY     {new} (a binary file which both sides changed: decide by hand)")
            continue
        if not dry:
            write(new, merged)
            if current != new:
                os.remove(current)
        conflicts = merged.count(b"\n<<<<<<< ")
        print(f"{'CONFLICT ' + str(conflicts) if conflicts else 'merged'}\t {new}")


if __name__ == "__main__":
    main()
