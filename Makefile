GO ?= go
TOOLS_DIR ?= .tools

GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION := v1.10.0
BENCHSTAT_VERSION := 96dec0409c4f16b8e0de81a3e6d909626e7b95b4
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint/$(GOLANGCI_LINT_VERSION)/golangci-lint
GOVULNCHECK := $(TOOLS_DIR)/govulncheck/$(GOVULNCHECK_VERSION)/govulncheck
BENCHSTAT := $(TOOLS_DIR)/benchstat/$(BENCHSTAT_VERSION)/benchstat

FUZZ_PACKAGE ?= ./internal/calendar
FUZZ_TARGET ?= FuzzDecodeEvent
FUZZ_TIME ?= 30s
BENCH ?= .
BENCH_COUNT ?= 1
BENCH_BEFORE ?= before.out
BENCH_AFTER ?= after.out

.PHONY: check tools fmt fmt-check lint test race coverage fuzz bench bench-compare vuln build

check: fmt-check lint test race vuln build

tools: $(GOLANGCI_LINT) $(GOVULNCHECK) $(BENCHSTAT)

$(GOLANGCI_LINT):
	mkdir -p "$(@D)"
	GOBIN="$(abspath $(@D))" $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	mkdir -p "$(@D)"
	GOBIN="$(abspath $(@D))" $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

$(BENCHSTAT):
	mkdir -p "$(@D)"
	GOBIN="$(abspath $(@D))" $(GO) install golang.org/x/perf/cmd/benchstat@$(BENCHSTAT_VERSION)

fmt: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" fmt

fmt-check: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" fmt --diff

lint: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" config verify
	"$(GOLANGCI_LINT)" run --build-tags=e2e ./...

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

coverage:
	$(GO) test -cover ./...

fuzz:
	$(GO) test -run '^$$' -fuzz '^$(FUZZ_TARGET)$$' -fuzztime "$(FUZZ_TIME)" "$(FUZZ_PACKAGE)"

bench:
	$(GO) test -run '^$$' -bench "$(BENCH)" -benchmem -count "$(BENCH_COUNT)" ./...

bench-compare: $(BENCHSTAT)
	"$(BENCHSTAT)" "$(BENCH_BEFORE)" "$(BENCH_AFTER)"

vuln: $(GOVULNCHECK)
	"$(GOVULNCHECK)" ./...

build:
	$(GO) build ./...
