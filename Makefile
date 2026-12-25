RUN := scripts/run.sh

.PHONY: build test vet

build:
	$(RUN) go build ./...

test:
	CGO_ENABLED=1 $(RUN) go test -race ./...

vet:
	$(RUN) go vet ./...
	$(RUN) sh -c 'out=$$(gofmt -l .) && [ -z "$$out" ] || { echo "$$out"; exit 1; }'
