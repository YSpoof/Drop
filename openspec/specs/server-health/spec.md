# server-health Specification

## Purpose

Lets the deployment and an operator check that the server process is alive and which build it runs.

## Requirements

### Requirement: Health endpoint
The server SHALL answer `GET /health` and `HEAD /health` with status 200, content type `application/json`, `Cache-Control: no-store`, and the body `{"ok":true,"sha":"<build>"}`, where `<build>` is the build identifier given at compile time, or `dev` when none was given. Other methods SHALL be answered with status 405.

#### Scenario: Deployed build
- **WHEN** a server built with identifier `3372a14` receives `GET /health`
- **THEN** it answers 200 with body `{"ok":true,"sha":"3372a14"}`

#### Scenario: Local build
- **WHEN** a server built without an identifier receives `GET /health`
- **THEN** the body is `{"ok":true,"sha":"dev"}`

#### Scenario: Wrong method
- **WHEN** the server receives `POST /health`
- **THEN** it answers with status 405

### Requirement: Listening address and shutdown
The server SHALL listen on the port given by the environment variable `PORT`, or 4321 when it is unset or empty. On SIGINT or SIGTERM the server SHALL stop accepting connections and exit within 5 seconds.

#### Scenario: Default port
- **WHEN** the server starts with `PORT` unset
- **THEN** it accepts connections on port 4321

#### Scenario: Shutdown
- **WHEN** the server receives SIGTERM while clients are connected
- **THEN** the process exits within 5 seconds
