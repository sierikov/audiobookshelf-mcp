BINARY    := audiobookshelf-mcp
MAIN      := ./cmd/audiobookshelf-mcp
GO        := go
GOFLAGS   :=
MCPB_FILE := audiobookshelf-mcp.mcpb
# The version the binary reports, stamped in at link time as GoReleaser does:
# make build VERSION=0.4.1. It defaults to what git says about this checkout,
# or to dev outside one.
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
MODULE    := github.com/sierikov/audiobookshelf-mcp

.PHONY: all build test lint fmt vet check clean mcpb mocks toolsnaps snapshot

all: check build

build:
	$(GO) build $(GOFLAGS) -ldflags "-X $(MODULE)/internal/buildinfo.version=$(VERSION)" -o $(BINARY) $(MAIN)

mcpb: build
	@if [ ! -f icon.png ]; then echo "ERROR: icon.png not found — add a 512x512 PNG icon to the project root first"; exit 1; fi
	zip -j $(MCPB_FILE) manifest.json icon.png $(BINARY)
	@echo "Built $(MCPB_FILE) — drag it into Claude Desktop to install"

test:
	$(GO) test ./...

mocks:
	$(GO) tool mockery

# Rewrites internal/tools/__toolsnaps__ from the tools as a client lists them.
# Run it after changing a tool on purpose, and commit the snapshots with the
# change; the tests fail while a snapshot differs from its tool.
toolsnaps:
	UPDATE_TOOLSNAPS=true $(GO) test ./internal/tools/ -run '^TestToolSnapshots$$'

lint:
	golangci-lint run ./...

# gofmt and goimports take paths, not package patterns: . is every file under
# here. goimports runs without -local: that would regroup the imports of the
# generated mocks, which the linter leaves alone and make mocks writes the
# other way.
fmt:
	gofmt -w .
	goimports -w .

vet:
	$(GO) vet ./...

check: fmt vet lint test

clean:
	rm -f $(BINARY) $(MCPB_FILE)
	rm -rf dist

snapshot:
	go run github.com/goreleaser/goreleaser/v2@v2.19.0 release --snapshot --clean
