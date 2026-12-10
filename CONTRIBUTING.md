# Contributing to icsd

## Go source and reviews

Follow idiomatic Go naming and preserve initialisms such as ID, UID, API, HTTP, URL, SQL and JSON. Write source comments, GoDoc and error messages in English. Document exported declarations and explain implementation choices when the reason is not apparent from the code. [Effective Go](https://go.dev/doc/effective_go), [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments).

Use UTF-8 and LF in source files. The iCalendar encoder emits UTF-8 with CRLF on the wire. Format through golangci-lint, which runs gofumpt with the extra rules and goimports. [RFC 5545 §3.1](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.1), [golangci-lint formatters](https://golangci-lint.run/docs/formatters/).

Handle errors at the point where you can act on them. Wrap errors with `%w` when callers need the cause, and use `errors.Is` or `errors.As` to inspect wrapped errors. Functions that accept a context take `context.Context` as the first argument. Release response bodies, rows, statements and transactions on all paths. Bound work on untrusted input and give background goroutines a cancellation and shutdown path.

The lint configuration covers correctness, security, error handling, unused code, HTTP and SQL resource use, and context propagation. If a finding requires a `nolint` directive, name the affected linter and explain why the code is safe at that location. Verify configuration changes with the pinned golangci-lint version through `make lint`.

## Local checks

Use the Go version pinned in the [quality workflow](.github/workflows/quality.yml) to reproduce CI. The [Makefile](Makefile) installs tools at fixed versions under `.tools/`. Tool installation uses `go install` with a version suffix, so development tools stay outside the application module and production image.

| Command | Purpose |
| --- | --- |
| `make fmt` | Apply gofumpt and goimports. |
| `make fmt-check` | Verify formatting and show diffs. |
| `make lint` | Validate the lint configuration and analyze the Go packages. |
| `make test` | Run unit and integration tests, including the conformance fixtures. |
| `make race` | Run tests with the race detector. |
| `make coverage` | Report package coverage. |
| `make vuln` | Scan code reachability against the Go vulnerability database. |
| `make build` | Compile all Go packages. |
| `make check` | Run the same six gates as CI. |
| `make fuzz FUZZ_TIME=1m` | Exercise event decoding and ICS encoding with native Go fuzzing. Override `FUZZ_PACKAGE` and `FUZZ_TARGET` for another fuzz target. |
| `make bench BENCH=EventFormat` | Run the calendar format benchmark and report allocations. |

## Test organization

Place unit tests, package integration tests, benchmarks and fuzz targets beside the source in `*_test.go` files. Prefer `package <name>_test` for exported behavior. Use `package <name>` when the test needs access to package internals.

Keep fixtures and golden files in the owning package's `testdata/` directory. The [calendar fixture manifest](internal/calendar/testdata/calendar-conformance.json) is shared with the format documentation. Use `tests/integration/` for suites that test several packages together when they need their own package. Reserve `tests/e2e/` for full-system suites.

Use Go's `testing` package and table-driven cases where inputs share the same assertions. Keep regular tests deterministic and isolated with fixed clocks, `t.TempDir()` for temporary databases, and local test doubles for external dependencies. Run regular tests with `go test ./...`.

## Performance work

Collect repeated runs on the same machine and Go toolchain when comparing changes. Save results from each revision separately, then use the pinned benchstat command. [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat).

```sh
make -s bench BENCH=EventFormat BENCH_COUNT=10 > before.out
make -s bench BENCH=EventFormat BENCH_COUNT=10 > after.out
make bench-compare BENCH_BEFORE=before.out BENCH_AFTER=after.out
```

Use the Go profiler or execution tracer to investigate a measured bottleneck. [Go diagnostics](https://go.dev/doc/diagnostics).

```sh
go test ./internal/calendar -run '^$' -bench EventFormat -cpuprofile /tmp/icsd-cpu.out -o /tmp/icsd-calendar.test
go tool pprof /tmp/icsd-calendar.test /tmp/icsd-cpu.out
go test ./internal/calendar -run TestConformanceFixtures -trace /tmp/icsd-trace.out -o /tmp/icsd-calendar.test
go tool trace /tmp/icsd-trace.out
```
