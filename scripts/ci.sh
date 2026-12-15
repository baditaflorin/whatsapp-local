#!/bin/sh
# Format check, vet, tests and the darwin binaries (arm64 and amd64). It needs
# only Go, so it runs on any CI host or inside a golang container:
#   sh scripts/ci.sh [VERSION]
# `make check dist` does the same without `go mod tidy`.
set -eu
version=${1:-dev}
export GOFLAGS=-buildvcs=false CGO_ENABLED=0

go mod tidy
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "gofmt: these files need formatting:" >&2
	echo "$unformatted" >&2
	exit 1
fi
go vet ./...
go test -count=1 ./...

rm -rf dist
# wa-snapshot carries its own hand-set version and no build stamp, so the
# same source builds the same binary and keeps its Full Disk Access grant.
for arch in arm64 amd64; do
	mkdir -p "dist/darwin-$arch"
	GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/darwin-$arch/wa-snapshot" ./cmd/wa-snapshot
	GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/darwin-$arch/wa" ./cmd/wa
done
ls -l dist/darwin-*
