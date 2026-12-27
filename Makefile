RUN := scripts/run.sh
BUILD_SHA ?= dev

# The Tailwind compiler starts many threads, and its first run downloads it.
GENERATE := $(RUN) -m 3G -t 1024 -s 600 go tool templstack generate internal/web internal/web/pagetest/testdata/kept
GENERATED_SUMS = find internal/web -name '*_templ.go' -o -name '*_templstack.go' -o -name '*_templstack.css' | sort | xargs sha256sum

.PHONY: bench bench-web build build-cli build-desktop clients dev generate test test-desktop test-web vet winres

build:
	$(RUN) go build -trimpath -ldflags "-s -w -X drop/internal/build.Version=$(BUILD_SHA)" -o bin/server ./cmd/server

# The Go code of the templates, the routes and the stylesheet.
generate:
	$(GENERATE)

# The server on port 4321, built again after each change. It has no time limit.
# Ctrl-C does not reach the process group that the runner makes, so pass it on.
dev:
	@$(RUN) -m 4G -t 1024 -s 0 go tool templstack dev ./cmd/server & trap "kill $$!" INT TERM; wait; wait

test:
	CGO_ENABLED=1 $(RUN) -m 2G -s 1800 go test -race -timeout 25m ./...

# The client programs that the server offers for download, where their code exists.
clients:
	BUILD_SHA=$(BUILD_SHA) $(RUN) -m 2G -s 600 scripts/build-clients.sh internal/downloads/files

# The command-line client for both systems.
build-cli:
	BUILD_SHA=$(BUILD_SHA) $(RUN) -m 2G -s 600 scripts/build-clients.sh bin drop

# The desktop app for both systems, with the CLI that the same script builds.
build-desktop:
	BUILD_SHA=$(BUILD_SHA) $(RUN) -m 2G -s 600 scripts/build-clients.sh bin

# The committed resources of the Windows program, from cmd/desktop/winres.
winres:
	$(RUN) -s 300 go tool go-winres make --arch amd64 --in cmd/desktop/winres/winres.json --out cmd/desktop/rsrc

# The tests of the desktop app that start a real browser.
test-desktop:
	DROP_DESKTOP_TESTS=1 CGO_ENABLED=1 $(RUN) -m 2G -t 512 -s 2400 go test -race -count=1 -p 1 -timeout 35m ./internal/desktop/... ./cmd/desktop/...

# The browser tests: headless Chrome needs more memory, tasks and time.
# With DROP_FIREFOX=<binary> the engine's unit pages and one transfer with the Go
# engine run in Firefox too.
test-web:
# One package at a time: two browsers at once disturb each other's network.
	DROP_WEB_TESTS=1 CGO_ENABLED=1 $(RUN) -m 3G -t 512 -s 7500 go test -race -count=1 -p 1 -timeout 120m ./internal/web/...

# The speed of the engine between two clients of this computer, with other buffer
# sizes: 24 transfers of 1 GiB. Only when the computer is free. DROP_BENCH_LABEL
# names the run in its lines, for example idle or load.
bench:
	DROP_BENCH=1 CGO_ENABLED=0 $(RUN) -m 2G -s 7200 go test -count=1 -v -timeout 115m -run '^TestSpeed$$' ./internal/rtc/

# The speed of a transfer between the browser engine and the Go engine. Only when the
# computer is free.
bench-web:
	DROP_WEB_BENCH=1 DROP_WEB_TESTS=1 CGO_ENABLED=0 $(RUN) -m 2G -t 512 -s 3600 go test -count=1 -v -timeout 55m -run '^TestBench' ./internal/web/enginetest/

# Generates again and fails when a generated file was not up to date.
vet:
	@before=$$($(GENERATED_SUMS)); $(GENERATE) || exit 1; after=$$($(GENERATED_SUMS)); \
	[ "$$before" = "$$after" ] || { echo "generated files that were not up to date:"; \
	printf '%s\n' "$$before" "$$after" | sort | uniq -u | cut -c67- | sort -u; exit 1; }
	$(RUN) go vet ./...
	$(RUN) sh -c 'out=$$(gofmt -l cmd internal) && [ -z "$$out" ] || { echo "$$out"; exit 1; }'
