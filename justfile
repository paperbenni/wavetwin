set shell := ["bash", "-cu"]

default: list

list:
    @just --list

bun-install:
    bun install

types:
    bun run types:check

build: bun-install
    bun run build
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o wavetwin .

web: build
    ./wavetwin web

test:
    go test ./...

check:
    go vet ./...
    @files="$(gofmt -l $(find . -name '*.go' -not -path './node_modules/*'))"; if [ -n "$files" ]; then echo "gofmt needed:"; echo "$files"; exit 1; fi
    bun run check
