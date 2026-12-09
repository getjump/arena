#!/bin/sh
set -eu
cd "$(dirname "$0")/.."

step() { printf '\n== %s\n' "$1"; }

step format
out=$(gofmt -l .)
[ -z "$out" ] || { echo "$out"; exit 1; }

step vet
go vet ./...

step test
go test -count=1 -race ./...

step checkptr
go test -count=1 -gcflags=all=-d=checkptr=2 ./...

step gccheckmark
GODEBUG=gccheckmark=1 go test -count=1 ./...

step cross-vet
for t in linux/arm64 linux/386 linux/arm windows/amd64 windows/386 freebsd/amd64 js/wasm wasip1/wasm; do
	GOOS=${t%/*} GOARCH=${t#*/} go vet ./...
done

step fuzz
fuzztime=${FUZZTIME:-10s}
for pkg in $(go list -f '{{if .TestGoFiles}}{{.ImportPath}}{{end}}' ./...); do
	if go test -list '^FuzzModel$' "$pkg" | grep -q '^FuzzModel$'; then
		go test -run '^$' -fuzz '^FuzzModel$' -fuzztime "$fuzztime" "$pkg"
	fi
done

echo ok
