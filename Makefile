# whatsapp-local: build, test and install with plain Go. There is no cgo, so a
# C compiler is not needed; the Go version is the one in go.mod.
#
#   make build     wa and wa-snapshot for this Mac, into dist/darwin-ARCH/
#   make check     gofmt, go vet and the tests
#   make dist      both Mac architectures, as scripts/ci.sh builds them
#   make install   make build, then scripts/install.sh
#   make test-scripts   install.sh against a throwaway HOME (macOS only)
#
# GOFLAGS=-buildvcs=false is deliberate: wa-snapshot must not carry a build
# stamp, so the same source and Go version give the same binary. macOS ties the
# Full Disk Access grant to the exact binary, so a different one needs a new grant.

GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
ARCH    ?= $(if $(filter arm64 aarch64,$(shell uname -m)),arm64,amd64)

export CGO_ENABLED = 0
export GOFLAGS = -buildvcs=false

.PHONY: build dist check fmt-check vet test install test-scripts clean

build:
	$(call mac,$(ARCH))

dist:
	$(call mac,arm64)
	$(call mac,amd64)

define mac
	mkdir -p dist/darwin-$(1)
	GOOS=darwin GOARCH=$(1) $(GO) build -trimpath -ldflags "-s -w" -o dist/darwin-$(1)/wa-snapshot ./cmd/wa-snapshot
	GOOS=darwin GOARCH=$(1) $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o dist/darwin-$(1)/wa ./cmd/wa
endef

check: fmt-check vet test

fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then echo "gofmt: these files need formatting:"; echo "$$unformatted"; exit 1; fi

vet:
	$(GO) vet ./...

test:
	$(GO) test -count=1 ./...

install: build
	sh scripts/install.sh

test-scripts:
	sh scripts/test-install.sh

clean:
	rm -rf dist
