#!/usr/bin/env python3
"""Mutation test of the circuits of stage B.

For every line of the constraint files which holds an api.AssertIsEqual( or an api.ToBinary(, the check is made a no-op (it becomes
api.Add(, which has the same arguments and builds a wire nothing uses, so the mutant compiles) and the tests of the circuit run: the
mutant must be killed (a test fails). A mutant which does not build is an error, not a kill. The lines of core.go are shared, so they
are mutated twice, against the tests of register and against the tests of exit: each must kill it. Mutants which the tests are known
not to need are in KEPT with the reason; one which is in KEPT and is killed is an error too (the list is stale).
Besides, SUBS are hand written mutants (a different line, not a no-op).

  python3 mutants.py        run all, exit 1 if anything is wrong
"""
import concurrent.futures as cf, os, re, shutil, subprocess, sys, tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ENV = dict(os.environ, GOFLAGS="-mod=mod", GOPROXY="off")

# the tests which must kill a mutant of a file: lists of -run patterns, a mutant is killed if any of them fails
SETS = {
    "register": ["TestRegisterCases", "TestBindsEveryPublicInput/register$"],
    "exit": ["TestExit", "TestBindsEveryPublicInput/exit$"],
    "deposit": ["TestDeposit", "TestBindsEveryPublicInput/deposit$"],
    "bond": ["TestBond", "TestExitThenBond", "TestBindsEveryPublicInput/bond$"],
    "unshield": ["TestUnshield", "TestBindsEveryPublicInput/unshield$"],
}
FILES = {
    "core.go": ["register", "exit"],
    "register.go": ["register"],
    "exit.go": ["exit"],
    "deposit.go": ["deposit"],
    "bond.go": ["bond"],
    "unshield.go": ["unshield"],
}

# (file, line text, set) -> why the tests do not need it. Each is argued, and the argument is re-checked by the mutant being killed
# as soon as it stops holding (a mutant in this list which is killed is an error).
KEPT = {
    ("core.go", "c.api.ToBinary(a, n)", "exit"): "the left side of a comparison in exit is a term plus one (born, below 2^16 by its own check, or a key term, below 2^16 by its bits)",
    ("core.go", "c.api.ToBinary(b, n)", "exit"): "the right side is the judged count, a public input of the node (at most 65,536); the comparison is right for every b below 2^33 and fails above",
    ("core.go", "c.api.ToBinary(a, n)", "register"): "the same: a term plus one, below 2^16 by its own bits (the new term, the key terms) or the rate (a leaf of the chain)",
    ("core.go", "c.api.ToBinary(b, n)", "register"): "the same: the judged count of the node, or a value below 2^16 by its own check; a count of 2^32 or p-1 is refused by the comparison itself (tested)",
    ("register.go", "api.AssertIsEqual(api.IsZero(bind), 0)", "register"): "the hash of the relayer binds the public input by itself (the mutant which drops the relayer from it is killed)",
    ("core.go", "api.ToBinary(q, 96)", "exit"): "exit has no floor but its last range check, 96 bits of the balance after the fee, bounds q and the balance (the same as register)",
    ("core.go", "api.ToBinary(bal, 97) // no wrap, the balance stays below 2^96 (the caller's final range check)", "exit"): "the same: the final 96 bit check of exit",
    ("core.go", "api.ToBinary(bal, 97) // no wrap, the balance stays below 2^96 (the caller's final range check)", "register"): "the final floor check of register (96 bits) bounds the balance",
    ("core.go", "api.ToBinary(q, 96)", "register"): "the final floor check of register",
    ("register.go", "api.ToBinary(bal, 96)", "register"): "the final floor check of register",
}

# (name, file, old, new, set)
SUBS = [
    ("register: the relayer hash does not use the relayer", "register.go", "c.h(DomBind, cir.Relayer, cir.Nullifier)", "c.h(DomBind, cir.Nullifier, cir.Nullifier)", "register"),
    ("register: the slot order is not strict", "core.go", "c.leq(api.Add(s.T[0], 1), s.T[1])", "c.leq(s.T[0], s.T[1])", "register"),
    ("exit: the slot order is not strict", "core.go", "c.leq(api.Add(s.T[0], 1), s.T[1])", "c.leq(s.T[0], s.T[1])", "exit"),
    ("exit: born <= judged count (not <)", "exit.go", "c.leq(api.Add(cir.Born, 1), cir.JudgedCount)", "c.leq(cir.Born, cir.JudgedCount)", "exit"),
    ("exit: the relayer hash does not use the relayer", "exit.go", "c.h(DomBind, cir.Relayer, cir.Nullifier)", "c.h(DomBind, cir.Nullifier, cir.Nullifier)", "exit"),
    ("exit: the value note has the tag of a seat note", "exit.go", "c.h(DomValue, owner, rhoOut, bal)", "c.h(DomNote, owner, rhoOut, bal, 0, 0, 0, 0, 0)", "exit"),
    ("exit: the output rho has index 1", "exit.go", "c.h(DomRho, cir.Nullifier, 0)", "c.h(DomRho, cir.Nullifier, 1)", "exit"),
    ("exit: the judged flag ignores the judged count", "core.go", "c.leq(api.Add(s.T[i], 1), jc)", "1", "exit", "survived"),
    ("register: the judged flag ignores the judged count", "core.go", "c.leq(api.Add(s.T[i], 1), jc)", "1", "register"),
    ("exit: slot 0 may be unjudged", "exit.go", "api.AssertIsEqual(un[0], 0)", "api.AssertIsEqual(api.Mul(un[0], un[1]), 0)", "exit"),
    ("exit: slot 1 may be unjudged", "exit.go", "api.AssertIsEqual(un[1], 0)", "api.AssertIsEqual(api.Mul(un[0], un[1]), 0)", "exit"),
    ("bond: the sum has no fee", "bond.go", "api.Add(cir.SeatSize, cir.Change, cir.Fee)", "api.Add(cir.SeatSize, cir.Change)", "bond"),
    ("bond: the sum has no seat", "bond.go", "api.Add(cir.SeatSize, cir.Change, cir.Fee)", "api.Add(cir.Change, cir.Fee)", "bond"),
    ("bond: both outputs have the rho of index 0", "bond.go", "c.h(DomRho, cir.Nullifier, 1)", "c.h(DomRho, cir.Nullifier, 0)", "bond"),
    ("bond: the relayer hash does not use the relayer", "bond.go", "c.h(DomBind, cir.Relayer, cir.Nullifier)", "c.h(DomBind, cir.Nullifier, cir.Nullifier)", "bond"),
    ("bond: the spent note has the tag of a seat note", "bond.go", "c.h(DomValue, owner, cir.Rho, cir.Value)", "c.h(DomNote, owner, cir.Rho, cir.Value, 0, 0, 0, 0, 0)", "bond"),
    ("unshield: the sum has no fee", "unshield.go", "api.Add(cir.Amount, cir.Change, cir.Fee)", "api.Add(cir.Amount, cir.Change)", "unshield"),
    ("unshield: the sum has no amount", "unshield.go", "api.Add(cir.Amount, cir.Change, cir.Fee)", "api.Add(cir.Change, cir.Fee)", "unshield"),
    ("unshield: the relayer hash does not use the relayer", "unshield.go", "c.h(DomBind, cir.Relayer, cir.Nullifier)", "c.h(DomBind, cir.Nullifier, cir.Nullifier)", "unshield"),
    ("deposit: the commitment has no born", "deposit.go", "cir.SeatSize, cir.Born, 0, 0, 0, 0)", "cir.SeatSize, 3, 0, 0, 0, 0)", "deposit"),
    ("deposit: the commitment has no seat size", "deposit.go", "cir.Rho, cir.SeatSize, cir.Born", "cir.Rho, 1000000, cir.Born", "deposit"),
]


def sh(cmd, cwd):
    return subprocess.run(cmd, cwd=cwd, env=ENV, capture_output=True, text=True)


def verdict(work, setname):
    """'build' if the code does not build, 'killed' if a test of the set fails, else 'survived'"""
    if sh(["go", "vet", "."], work).returncode != 0:
        return "build"
    for pat in SETS[setname]:
        if sh(["go", "test", "-count=1", "-run", pat, "."], work).returncode != 0:
            return "killed"
    return "survived"


def neuter(line):
    for fn in ("api.AssertIsEqual(", "api.ToBinary("):
        if fn in line:
            return line.replace(fn, "api.Add(", 1)
    return None


def main():
    jobs = []  # (label, file, mutated text of the file, expected, set)
    for fname, sets in FILES.items():
        src = open(os.path.join(HERE, fname)).read().split("\n")
        for i, line in enumerate(src):
            new = neuter(line)
            if new is None or line.strip().startswith("//") or ":=" in line:
                continue  # a computation whose result is used (a range check by the bits it returns) is not a check
            mut = src[:i] + [new] + src[i + 1:]
            for s in sets:
                key = (fname, line.strip(), s)
                expect = "survived" if key in KEPT else "killed"
                jobs.append((f"{fname}:{i+1} [{s}] {line.strip()[:70]}", fname, "\n".join(mut), expect, s))
    for sub in SUBS:
        name, fname, old, new, s = sub[:5]
        expect = sub[5] if len(sub) > 5 else "killed"
        text = open(os.path.join(HERE, fname)).read()
        if old not in text:
            print("WRONG the substitution does not apply:", name)
            return 1
        jobs.append((name, fname, text.replace(old, new, 1), expect, s))

    tmp = tempfile.mkdtemp(prefix="mutants-")
    nworkers = min(8, os.cpu_count() or 2)
    workdirs = []
    for w in range(nworkers):
        d = os.path.join(tmp, str(w))
        shutil.copytree(HERE, d, ignore=shutil.ignore_patterns("testdata", ".git"))
        workdirs.append(d)
    free = list(workdirs)
    import threading
    lock = threading.Lock()

    def one(job):
        label, fname, text, expect, s = job
        with lock:
            d = free.pop()
        try:
            for f in FILES:
                shutil.copyfile(os.path.join(HERE, f), os.path.join(d, f))
            open(os.path.join(d, fname), "w").write(text)
            got = verdict(d, s)
        finally:
            with lock:
                free.append(d)
        return label, expect, got

    # the baseline
    if sh(["go", "test", "-count=1", "."], HERE).returncode != 0:
        print("the tests fail without a mutant")
        return 1
    bad = 0
    killed = kept = 0
    with cf.ThreadPoolExecutor(nworkers) as ex:
        for label, expect, got in ex.map(one, jobs):
            if got == expect:
                print(f"ok    {expect:8s} {label}")
                killed += got == "killed"
                kept += got == "survived"
            else:
                bad = 1
                print(f"WRONG {got} (wanted {expect}) {label}")
    shutil.rmtree(tmp, ignore_errors=True)
    print(f"{len(jobs)} mutants: {killed} killed, {kept} kept, {'ERRORS' if bad else 'no error'}")
    return bad


sys.exit(main())
