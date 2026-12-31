# deployment Specification

## Purpose

Defines how a version of Drop is built into one image, which client programs it carries, and how it reaches production and is configured there.

## Requirements

### Requirement: One image
The deployment SHALL be one Docker image that is based on `scratch` and holds one server executable with the page, all static files and the client programs inside it. The container SHALL need no volume, no other container and no file from outside, and SHALL listen on port 4321.

#### Scenario: Start
- **WHEN** the image is started with only its port published
- **THEN** `/health`, `/` and `/ws` answer

#### Scenario: Read-only container
- **WHEN** the container runs with a read-only file system
- **THEN** the server works as before

### Requirement: Build without other toolchains
Building the image or `make build` from a fresh checkout SHALL need only Go, a POSIX shell and the Go modules named in `go.mod`. It SHALL NOT need Node.js, a CSS compiler or a code generator: generated Go code and the built stylesheet SHALL be part of the repository.

#### Scenario: Fresh checkout
- **WHEN** a developer clones the repository on a computer with Go and without Node.js and runs `make build`
- **THEN** `bin/server` is built and serves the page with its styles

#### Scenario: Empty build container
- **WHEN** the image is built on a computer with an empty module cache and without credentials
- **THEN** every module is found and the build succeeds

### Requirement: Generated files match their sources
The repository SHALL offer one command that generates all generated files again and fails when the result differs from the files in the checkout. `make vet` SHALL include it.

#### Scenario: Forgotten generation
- **WHEN** a developer changes a template, does not generate, and runs `make vet`
- **THEN** the command fails and names the file that differs

### Requirement: Build identifier
The image build SHALL accept the argument `BUILD_SHA` and put it into the server and into every client program of the image. Without the argument it SHALL be `dev`.

#### Scenario: Image of a commit
- **WHEN** the image is built with `BUILD_SHA` equal to the commit
- **THEN** `/health` reports that commit, and the CLI of the same image prints it with `--version`

### Requirement: Client programs in the image
The image build SHALL compile each client program whose source exists in the checkout, for Linux and Windows on x64, and embed it under its stable name: `Drop-cli-linux_x64`, `Drop-cli-win_x64.exe`, `Drop-linux_x64` and `Drop-win_x64.exe`. A client whose source does not exist SHALL be left out without an error. A client whose source exists and does not compile SHALL fail the build.

#### Scenario: Before the desktop app exists
- **WHEN** the image is built from a checkout with the CLI and without the desktop app
- **THEN** the build succeeds, `/downloads/` serves the two CLI files, and the two desktop files answer 404

#### Scenario: Broken client
- **WHEN** the source of the CLI does not compile for Windows
- **THEN** the image build fails

### Requirement: Local builds without clients
`make build`, `make test` and `go build ./...` SHALL work without any client program having been built.

#### Scenario: Tests on a fresh checkout
- **WHEN** `make test` runs on a checkout where no client was built
- **THEN** the server package compiles, and a request for a client answers 404

### Requirement: Rollout from the main branch
A push to `main` SHALL build the image with the commit as `BUILD_SHA`, push it to the registry under the commit and `latest`, and update the Swarm service to the image of the commit. A failed build SHALL leave the running version untouched. The pipeline SHALL run no tests.

#### Scenario: Push
- **WHEN** a commit is pushed to `main`
- **THEN** after the workflow `/health` in production reports this commit

#### Scenario: Client programs in production
- **WHEN** v2 has been rolled out
- **THEN** all four addresses under `/downloads/` answer with a file

#### Scenario: Build error
- **WHEN** the image build of a pushed commit fails
- **THEN** the service keeps running the earlier image

### Requirement: Production address of clients
The image SHALL set `DROP_CLIENT_IP_HEADER` to `CF-Connecting-IP`, because production stands behind a Cloudflare Tunnel. A value given to the container SHALL win over it. The deployment notes SHALL say that the port must not be reachable except through the tunnel, because any other sender could choose its address.

#### Scenario: Production
- **WHEN** the container starts without configuration
- **THEN** its log says that client addresses come from the header `CF-Connecting-IP`

#### Scenario: Run without a tunnel
- **WHEN** the container starts with `DROP_CLIENT_IP_HEADER` set to an empty value
- **THEN** client addresses come from the socket

### Requirement: One running instance
Production SHALL run one instance, and an update SHALL stop the old instance before the new one starts, because codes live in memory and a page works only with files of its own build. Transfers between connected devices SHALL survive the update.

#### Scenario: Update during a transfer
- **WHEN** a new version is rolled out while two browsers exchange a file
- **THEN** the transfer completes, and both pages reconnect to signaling

#### Scenario: Update while a host waits
- **WHEN** a new version is rolled out while a host shows its code
- **THEN** the host reconnects and shows a valid code within 30 seconds after the server is back

### Requirement: Local development
`make dev` SHALL start the server on port 4321, generate templates and styles again after a change, restart, and reload open pages. It SHALL need no Node.js. A failed generation or build SHALL keep the running version and print the error.

#### Scenario: Edit of a template
- **WHEN** a developer saves a template while `make dev` runs and the page is open
- **THEN** the page reloads and shows the change

#### Scenario: Syntax error
- **WHEN** a developer saves a template with an error
- **THEN** the error is printed with its file and line, and the open page keeps working
