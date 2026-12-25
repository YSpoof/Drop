RUN := scripts/run.sh
BUILD_SHA ?= dev

.PHONY: build test vet

build:
	$(RUN) go build -trimpath -ldflags "-s -w -X drop/internal/build.Version=$(BUILD_SHA)" -o bin/server ./cmd/server

test:
	CGO_ENABLED=1 $(RUN) go test -race ./...

vet:
	$(RUN) go vet ./...
	$(RUN) sh -c 'out=$$(gofmt -l .) && [ -z "$$out" ] || { echo "$$out"; exit 1; }'
