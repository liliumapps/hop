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

# golangci-lint v2 (see .golangci.yml). CI always runs it; locally it runs when
# installed: https://golangci-lint.run/welcome/install/
lint:
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; \
	else echo "golangci-lint not installed: skipping lint (CI runs it)"; fi

check: fmt-check vet lint test

install: build
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/$(BINARY)
	@echo "Installed to $(PREFIX)/bin/$(BINARY)"
	@echo "Then add to ~/.zshrc:  eval \"\$$(hop init zsh)\""

clean:
	go clean
	rm -f ./$(BINARY)
