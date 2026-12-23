BINARY  := hop
PREFIX  ?= $(HOME)/.local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/liliumapps/hop/internal/cli.version=$(VERSION)

.PHONY: all build test test-install vet fmt-check lint check install herdr herdr-remove herdr-app clean

all: check build

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) .

test:
	go test -race ./...

# The release installer, against made-up local releases.
test-install:
	sh scripts/install_test.sh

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

check: fmt-check vet lint test test-install

install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/$(BINARY)
	@echo "Installed to $(PREFIX)/bin/$(BINARY)"
	@echo "Then add to ~/.zshrc:  eval \"\$$(hop init zsh)\""

# The Herdr plugin (herdr/README.md): links this checkout, so edits apply at once.
herdr: install
	@command -v herdr >/dev/null || { echo "herdr not found: see https://herdr.dev"; exit 1; }
	@herdr plugin link "$(CURDIR)/herdr" >/dev/null
	@echo "Linked the hop plugin to Herdr."
	@echo "Then add its keys to ~/.config/herdr/config.toml: see herdr/README.md"

herdr-remove:
	@herdr plugin unlink liliumapps.hop >/dev/null
	@echo "Removed the hop plugin from Herdr. hop itself stays installed."

# The Herdr desktop app: hop writes its mods into the app's own folder.
herdr-app: install
	@$(PREFIX)/bin/$(BINARY) init herdr-app

clean:
	go clean
	rm -f ./$(BINARY)
