#!/usr/bin/env bash
# Vendors github.com/supranational/blst by hand (vendor-sync.py cannot: the Go package includes C sources
# of directories which are not Go packages, `src` and `build`, by relative path).
#
# usage: .github/scripts/vendor-blst.sh <version>      (from the root of go-smilo)
#
# The version must work with the Go of CI: blst before v0.3.14 does not compile with Go 1.23 and later
# ("cannot define new methods on non-local type"). Also set the version in go.mod, go.sum and the
# `# github.com/supranational/blst` line of vendor/modules.txt.
set -euo pipefail

version=${1:?usage: vendor-blst.sh <version>}
module=github.com/supranational/blst
GOFLAGS=-mod=mod go mod download "$module@$version" >/dev/null
src="$(go env GOMODCACHE)/$module@$version"
dst=vendor/$module

rm -rf "$dst"
mkdir -p "$dst/bindings/go"
cp "$src/LICENSE" "$dst/"
cp "$src/bindings/blst.h" "$src/bindings/blst_aux.h" "$dst/bindings/"
cp "$src/bindings/go/blst.go" "$src/bindings/go/rb_tree.go" "$src/bindings/go/cgo_server.c" "$src/bindings/go/cgo_assembly.S" "$dst/bindings/go/"
cp -r "$src/src" "$dst/src"
cp -r "$src/build" "$dst/build"
chmod -R u+w "$dst"
echo "vendored $module $version into $dst"
