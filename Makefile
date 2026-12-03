BINARY  := pai
LDFLAGS := -s -w
# Where `make local` installs the built binary.
BINDIR  ?= $(HOME)/.local/bin

.PHONY: build install local test fmt vet deps clean verify verify-js

# SQLite session backend (pure Go, cgo-free).
build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/pai

# verify runs every check a commit must pass and prints only the failing step.
# Prefer it over running build/vet/fmt/test/harness by hand: one line when green,
# and the failing step in isolation when not. verify-js adds the real-DOM pass,
# which needs an external jsdom module (PAI_WEB_JSDOM).
verify:
	./scripts/verify.sh

verify-js:
	PAI_WEB_JSDOM="$${PAI_WEB_JSDOM:?set PAI_WEB_JSDOM to an external jsdom module path}" ./scripts/verify.sh

install:
	go install -ldflags="$(LDFLAGS)" ./cmd/pai

# Build and copy the binary into BINDIR (default ~/.local/bin) for local use.
# `make local BINDIR=/usr/local/bin` to deploy elsewhere.
local: build
	install -d "$(BINDIR)"
	install -m 0755 $(BINARY) "$(BINDIR)/$(BINARY)"

# Pre-fill the module cache. Run once after changing dependencies: without it,
# the first build can stall for ~30s if the module proxy is unreachable. Uses
# plain "go mod download" (not "all") so go.sum stays identical to `go mod tidy`.
deps:
	go mod download

test:
	go test ./...

fmt:
	gofmt -l -w ./cmd ./internal

vet:
	go vet ./...

clean:
	rm -f $(BINARY)
