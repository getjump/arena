# Contributing

Bug reports with a failing test are the most useful thing you can send. For a
new API or a change in behavior, open an issue first.

## Before sending a change

```
scripts/check.sh            # format, vet, race, checkptr, gccheckmark, cross vet, fuzz
FUZZTIME=60s scripts/check.sh
```

For a change to a hot path, include `benchstat` output for
`go test -run '^$' -bench . -count 10 ./bench` before and after.

Tests run on any platform; the `mmap` debug mode is exercised on Linux and
macOS only. Windows, BSD and wasm are checked with `go vet`.

## Rules the code follows

- Pure Go, no cgo, no `GOEXPERIMENT`, no dependencies, Go 1.23.
- Every typed entry point checks that `T` has no pointers.
- Behavior is checked against plain Go copies in `FuzzModel`. A new operation
  gets a case there and runs under all backings.
- A fix comes with a regression test that fails without it.
- Short godoc (one or two sentences) on the package and exported symbols
  only; no comments inside implementations. Names, tests and the README carry
  the rest.
- `gofmt` and `goimports -local github.com/getjump/arena`.

## Fuzz findings

A failing input found by `go test -fuzz` lands in `testdata/fuzz/`; commit it
with the fix, it then runs as a regular test.
