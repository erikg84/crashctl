BINARY     := crashctl
INSTALL_DIR := $(HOME)/.local/bin
CMD_DIR    := ./cmd/crashctl
PKG_DIR    := ./pkg/crashctl

.PHONY: build install test clean tidy

## build: compile the crashctl binary into ./bin/
build:
	@mkdir -p bin
	cd $(CMD_DIR) && go build -o ../../bin/$(BINARY) .
	@echo "Built: bin/$(BINARY)"

## install: build and install to ~/.local/bin/
install: build
	@mkdir -p $(INSTALL_DIR)
	cp bin/$(BINARY) $(INSTALL_DIR)/$(BINARY)
	@echo "Installed: $(INSTALL_DIR)/$(BINARY)"

## test: run tests in all modules
test:
	cd $(PKG_DIR) && go test ./...
	cd $(CMD_DIR) && go test ./...

## tidy: tidy go.mod in all modules
tidy:
	cd $(PKG_DIR) && go mod tidy
	cd $(CMD_DIR) && go mod tidy

## clean: remove build artifacts
clean:
	rm -rf bin/
	@echo "Cleaned."

## help: list all targets
help:
	@grep -E '^##' Makefile | sed 's/## //'
