#!/usr/bin/env python3
"""Make vendor/<module> equal to a version of the module, for the packages listed.

usage: python3 -I .github/scripts/vendor-sync.py [-n] <module> <version>

The packages are the ones `vendor/modules.txt` lists under the module, so edit that file
first (the `# <module> <version>` line, and a `## explicit` line with the packages for a
new module), and add the requirement to `go.mod`. The files are taken from the module
cache: `GOFLAGS=-mod=mod go get <module>@<version>` fills it.

`go mod vendor` is not used: go-smilo's vendor directory holds the test files of the
modules too, and a run changes every module at once. Check the script before a bump:
`vendor-sync.py -n <module> <the version vendored now>` prints no difference.

-n lists the differences and writes nothing. Run it from the root of go-smilo.
"""
import filecmp
import os
import shutil
import subprocess
import sys


def main():
    args = [a for a in sys.argv[1:] if a != "-n"]
    dry = "-n" in sys.argv[1:]
    if len(args) != 2:
        sys.exit(__doc__)
    module, version = args
    cache = subprocess.check_output(["go", "env", "GOMODCACHE"], text=True).strip()
    # module paths with capitals are escaped in the cache: A becomes !a
    escaped = "".join("!" + c.lower() if c.isupper() else c for c in module)
    root = os.path.join(cache, escaped + "@" + version)
    if not os.path.isdir(root):
        sys.exit("not in the module cache: %s (GOFLAGS=-mod=mod go get %s@%s)" % (root, module, version))

    packages, current = [], False
    for line in open("vendor/modules.txt").read().split("\n"):
        if line.startswith("# "):
            current = line.split()[1] == module
        elif current and line and not line.startswith("##"):
            packages.append(line)
    if not packages:
        sys.exit("vendor/modules.txt lists no package of " + module)

    differences = []
    for pkg in packages:
        src = os.path.join(root, pkg[len(module):].lstrip("/"))
        dst = os.path.join("vendor", pkg)
        want = {f for f in os.listdir(src) if os.path.isfile(os.path.join(src, f))}
        have = set()
        if os.path.isdir(dst):
            have = {f for f in os.listdir(dst) if os.path.isfile(os.path.join(dst, f))}
        for name in sorted(want | have):
            a, b = os.path.join(src, name), os.path.join(dst, name)
            if name not in want:
                differences.append("REMOVE " + b)
                if not dry:
                    os.remove(b)
            elif name not in have:
                differences.append("ADD    " + b)
            elif not filecmp.cmp(a, b, shallow=False):
                differences.append("CHANGE " + b)
            if not dry and name in want:
                os.makedirs(dst, exist_ok=True)
                shutil.copyfile(a, b)
    print("\n".join(differences))
    print("%d differences, %d packages" % (len(differences), len(packages)))


main()
