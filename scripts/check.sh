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

step allocvet
(cd cmd/allocvet && go test -count=1 ./...)

step fuzz
fuzztime=${FUZZTIME:-10s}
for pkg in $(go list -f '{{if .TestGoFiles}}{{.ImportPath}}{{end}}' ./...); do
	for fn in $(go test -list '^Fuzz.*Model$' "$pkg" | grep '^Fuzz'); do
		go test -run '^$' -fuzz "^${fn}\$" -fuzztime "$fuzztime" "$pkg"
	done
done

echo ok
