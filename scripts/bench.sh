#!/bin/sh
set -eu
out=${1:-bench.txt}
go test -run '^$' -bench . -benchtime 1s -count 6 -timeout 60m ./bench | tee "$out"
benchstat "$out"
