BINARY  := hop
PREFIX  ?= $(HOME)/.local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/liliumapps/hop/internal/cli.version=$(VERSION)

.PHONY: all build test vet fmt-check lint check install clean

all: check build

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) .

test:
	go test -race ./...

vet:
	go vet ./...

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

# golangci-lint v2 (see .golangci.yml), pinned to the version CI runs
# (.github/workflows/ci.yml; keep the two in sync). The release binary is
# downloaded once into .bin/, so `make check` lints exactly like CI.
GOLANGCI_LINT_VERSION := 2.4.0
GOLANGCI_LINT := .bin/golangci-lint-$(GOLANGCI_LINT_VERSION)
GOOS   := $(shell go env GOOS)
GOARCH := $(shell go env GOARCH)

$(GOLANGCI_LINT):
	@mkdir -p .bin
	@echo "Downloading golangci-lint $(GOLANGCI_LINT_VERSION)"
	@curl -fsSL https://github.com/golangci/golangci-lint/releases/download/v$(GOLANGCI_LINT_VERSION)/golangci-lint-$(GOLANGCI_LINT_VERSION)-$(GOOS)-$(GOARCH).tar.gz \
		| tar -xz -C .bin --strip-components=1 golangci-lint-$(GOLANGCI_LINT_VERSION)-$(GOOS)-$(GOARCH)/golangci-lint
	@mv .bin/golangci-lint $@

lint: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) run ./...

check: fmt-check vet lint test

install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/$(BINARY)
	@echo "Installed to $(PREFIX)/bin/$(BINARY)"
	@echo "Then add to ~/.zshrc:  eval \"\$$(hop init zsh)\""

clean:
	go clean
	rm -f ./$(BINARY)
