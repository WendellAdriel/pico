GO ?= go
GOLANGCI_LINT ?= golangci-lint
GOHAWK ?= gohawk
GOVULNCHECK ?= govulncheck
FUZZTIME ?= 30s
# Go minimizes each new input for up to 60s by default, which would use up a short FUZZTIME.
FUZZMINIMIZETIME ?= 1s
BENCH_RUNS ?= 5
# Tests fail, never skip, when the sandbox or the VCS tools are missing. Set either to 0 to allow the skips.
PICO_REQUIRE_SANDBOX ?= 1
PICO_REQUIRE_VCS_TOOLS ?= 1
export PICO_REQUIRE_SANDBOX PICO_REQUIRE_VCS_TOOLS

.PHONY: fmt fmt-check lint hawk test test-race coverage vuln verify build build-all check bench fuzz parity

fmt:
	$(GOLANGCI_LINT) fmt ./...

fmt-check:
	$(GOLANGCI_LINT) fmt --diff ./...

lint:
	$(GOLANGCI_LINT) run ./...

hawk:
	$(GOHAWK) ./...

test:
	$(GO) test -timeout 40m ./...

# The parity suite waits on PHP, so race runs on Pico's own packages, and the plain test run covers parity.
test-race:
	$(GO) test -race ./internal/... ./cmd/...

coverage:
	$(GO) test -timeout 40m -coverprofile=coverage.out ./...

vuln:
	$(GOVULNCHECK) ./...

verify:
	$(GO) mod verify

build:
	$(GO) build -trimpath -o bin/ ./cmd/pico

build-all:
	$(GO) run ./tools/build

check: fmt-check lint hawk verify test vuln

bench:
	$(GO) run ./benchmarks/cmd/bench -mode mirror -runs $(BENCH_RUNS)

# go test fuzzes one target at a time, so each target runs on its own for FUZZTIME.
fuzz:
	@set -e; for pkg in $$($(GO) list ./...); do \
		for target in $$($(GO) test -list '^Fuzz' $$pkg | grep '^Fuzz' || true); do \
			echo "$$pkg $$target"; \
			$(GO) test $$pkg -run '^$$' -fuzz "^$$target$$" -fuzztime $(FUZZTIME) -fuzzminimizetime $(FUZZMINIMIZETIME); \
		done; \
	done

# Fails, never skips, when PHP or the pinned Composer PHAR is unavailable.
parity:
	$(GO) test -count=1 -timeout 40m ./tests/parity/...
