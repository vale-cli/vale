#!/bin/sh
# Writes bin/wasm.mod, the module file the browser builds use.
#
# goldmark compiles two link patterns with a counted repeat, {1,256}, as it
# loads. Go compiles a counted repeat by recursing once per count, and in a
# browser each Go call is on the host's stack. A worker on a phone runs out
# of it before the module starts. The copy made here drops the count.
set -e

go mod download github.com/yuin/goldmark
src=$(go list -m -f '{{.Dir}}' github.com/yuin/goldmark)
if ! grep -q '{1,256}' "$src/extension/linkify.go"; then
	echo "mod.sh: goldmark's link patterns have changed" >&2
	exit 1
fi

mkdir -p bin
rm -rf bin/goldmark
cp -R "$src" bin/goldmark
chmod -R u+w bin/goldmark
sed 's/{1,256}/+/g' "$src/extension/linkify.go" > bin/goldmark/extension/linkify.go

cp go.mod bin/wasm.mod
cp go.sum bin/wasm.sum
echo 'replace github.com/yuin/goldmark => ./bin/goldmark' >> bin/wasm.mod
