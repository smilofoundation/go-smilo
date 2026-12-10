#!/usr/bin/env python3
"""cres.py FILE SPEC   resolve conflict hunks (diff3 markers) of FILE.
SPEC: one char per hunk, in order: o = ours, t = theirs, b = ours then theirs, B = theirs then ours.
A SPEC of a single char with a trailing * applies to all hunks (e.g. 't*').
cres.py FILE ?   lists the hunks with their line numbers and sizes."""
import re, sys

path, spec = sys.argv[1], sys.argv[2]
s = open(path).read().split("\n")
out, i, n = [], 0, 0
hunks = []
# first pass: parse
while i < len(s):
    if s[i].startswith("<<<<<<< "):
        start = i
        i += 1
        ours = []
        while not s[i].startswith("|||||||") and not s[i].startswith("======="):
            ours.append(s[i]); i += 1
        base = []
        if s[i].startswith("|||||||"):
            i += 1
            while not s[i].startswith("======="):
                base.append(s[i]); i += 1
        i += 1
        theirs = []
        while not s[i].startswith(">>>>>>> "):
            theirs.append(s[i]); i += 1
        i += 1
        hunks.append((start, ours, base, theirs))
        out.append(("H", len(hunks) - 1))
    else:
        out.append(("L", s[i])); i += 1
if spec == "?":
    for k, (st, o, b, t) in enumerate(hunks):
        print(f"hunk {k} line {st+1}: ours {len(o)} base {len(b)} theirs {len(t)}")
    sys.exit(0)
star = spec.endswith("*")
res = []
for kind, v in out:
    if kind == "L":
        res.append(v)
    else:
        c = spec[0] if star else spec[v]
        _, o, b, t = hunks[v]
        if c == "o": res += o
        elif c == "t": res += t
        elif c == "b": res += o + t
        elif c == "B": res += t + o
        else: raise SystemExit(f"bad spec {c}")
open(path, "w").write("\n".join(res))
print(f"{path}: {len(hunks)} hunks resolved")
