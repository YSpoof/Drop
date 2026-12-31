# server-static Specification

## Purpose

Delivers the web app from the Drop server: the page, its versioned files, the QR code of a share link and the downloads of the native clients, with the headers that keep the page safe and always current.

## Requirements

### Requirement: The page
The server SHALL answer `GET /` and `HEAD /` with the page as `text/html; charset=utf-8`, whatever the query. Its `Cache-Control` SHALL make browsers and proxies ask the server again on each load. The page SHALL be complete without a further request for markup: the home screen SHALL be readable before any script has run.

#### Scenario: Share link
- **WHEN** a browser requests `/?c=4821`
- **THEN** the server answers 200 with the same page as for `/`

#### Scenario: New deployment
- **WHEN** a new build is deployed and a user loads the page again
- **THEN** the answer is the page of the new build, not a stored copy

### Requirement: Unknown addresses
The server SHALL answer an address it does not know with status 404 and a page in pt-BR that links to `/`. A request for a file SHALL never be answered with the page instead.

#### Scenario: Mistyped address
- **WHEN** a browser requests `/abc`
- **THEN** the server answers 404 with a page that links to the home page

#### Scenario: Missing script
- **WHEN** a browser requests a script of an older build that is gone
- **THEN** the server answers 404 and the body is not the home page

### Requirement: Versioned files
Every script, stylesheet, font, icon and image of the page SHALL be loaded from an address that contains a hash of the content, and SHALL be answered with `Cache-Control: public, max-age=31536000, immutable`. A script that imports another by a relative path SHALL get the file of its own build. An address with the hash of another build SHALL be answered with 404 and `no-store`.

#### Scenario: Second visit
- **WHEN** a user opens the page twice with the same build
- **THEN** the second visit loads no script, style, font or icon from the server again

#### Scenario: Import between modules
- **WHEN** the entry script of a build imports another script by a relative path
- **THEN** the browser requests it under the same hash as the entry script

#### Scenario: File of an older build
- **WHEN** a request names a hash that is not the current one
- **THEN** the server answers 404 with `Cache-Control: no-store`

### Requirement: Files that must stay current
The service worker with the module it imports, the worker at the address of v1, the web manifest and `robots.txt` SHALL have fixed addresses and `Cache-Control: no-cache`.

#### Scenario: Service worker
- **WHEN** the server answers a request for a service worker script
- **THEN** the answer carries `Cache-Control: no-cache` and a JavaScript content type

### Requirement: Client downloads
The server SHALL serve the native clients that are part of its build at `/downloads/Drop-linux_x64`, `/downloads/Drop-win_x64.exe`, `/downloads/Drop-cli-linux_x64` and `/downloads/Drop-cli-win_x64.exe`, with `Content-Type: application/octet-stream`, `Content-Disposition: attachment` with the same file name, `Content-Length`, an `ETag` and `Cache-Control: no-cache`.

#### Scenario: Download of the CLI
- **WHEN** a browser requests `/downloads/Drop-cli-win_x64.exe` and the build contains it
- **THEN** the browser saves a file named `Drop-cli-win_x64.exe` whose content equals the embedded binary

#### Scenario: New release
- **WHEN** a client was downloaded, a new build is deployed, and the same address is requested again
- **THEN** the answer is the new binary

### Requirement: Missing clients
The server SHALL answer 404 with `Cache-Control: no-store` for a client that its build does not contain, for any other name under `/downloads/`, and for `/downloads/` itself.

#### Scenario: Desktop app not built yet
- **WHEN** the image was built before the desktop app exists and a request asks for `/downloads/Drop-linux_x64`
- **THEN** the server answers 404

#### Scenario: Other file
- **WHEN** a request asks for `/downloads/README.md` or `/downloads/../main.go`
- **THEN** the content of no file is sent

### Requirement: Partial downloads
The server SHALL accept a single byte range for a client download and answer 206 with `Content-Range`, and SHALL answer 416 for a range outside the file. With `If-Range` and another `ETag` it SHALL send the whole file.

#### Scenario: Continued download
- **WHEN** a request for a client carries `Range: bytes=1000000-`
- **THEN** the server answers 206 with the bytes from position 1,000,000 to the end

#### Scenario: Release changed in between
- **WHEN** a range request carries `If-Range` with the `ETag` of an older binary
- **THEN** the server answers 200 with the whole new binary

### Requirement: Download addresses of the service worker
The server SHALL answer a request below `/__download__/` with status 404 and `Cache-Control: no-store`, and never with a file or the page, because only the service worker of a browser knows these addresses.

#### Scenario: Request that passed the worker
- **WHEN** a request for `/__download__/abc` reaches the server
- **THEN** the server answers 404, and the browser saves no file

### Requirement: QR code of a share link
`GET /qr?c=<code>` SHALL answer with an SVG image of a QR code that holds exactly the share link of that code. The image SHALL have dark modules on a white background, a white margin of 4 modules, and error correction level M, also when the page is dark. The answer SHALL carry `Cache-Control: no-store`. A `c` that is not 4 decimal digits SHALL be answered with 400.

#### Scenario: Scan
- **WHEN** the page at `https://drop.example` shows the QR code for `4821` and a phone reads it
- **THEN** the phone opens `https://drop.example/?c=4821`

#### Scenario: Not a code
- **WHEN** a request asks for `/qr?c=https://other.example`
- **THEN** the server answers 400 and no image

### Requirement: Origin of links
The server SHALL build the origin of a share link from the host of the request, with the scheme `https` when the request came over TLS or carries `X-Forwarded-Proto: https`, and `http` otherwise. The link in the QR code and the link that the page copies SHALL be equal.

#### Scenario: Behind the tunnel
- **WHEN** a request arrives over HTTP with `Host: drop.example` and `X-Forwarded-Proto: https`
- **THEN** the QR code holds a link that begins with `https://drop.example/`

#### Scenario: Local server
- **WHEN** the page is opened at `http://localhost:4321`
- **THEN** both links begin with `http://localhost:4321/`

### Requirement: Addresses of v1
The server SHALL answer `GET /share` and `GET /share/`, with any query, with a redirect to `/` that browsers do not store. The query SHALL be dropped, because a code of v1 names no session. The server SHALL answer `GET /_app/version.json`, in every configuration, with a JSON object whose `version` no build of v1 had, and browsers SHALL NOT store the answer: an open page of v1 asks this address for the version of the site and offers to load the site again when it differs.

#### Scenario: Old link
- **WHEN** a user opens the bookmark `/share/?hostid=abc&code=0312`
- **THEN** the browser shows the home page at `/`

#### Scenario: Open page of v1 asks for the version
- **WHEN** a page of v1 that is still open requests `GET /_app/version.json`
- **THEN** the answer is `{"version":"v2"}` as `application/json` with `Cache-Control: no-store`

### Requirement: Security headers
Every answer of the server SHALL carry `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, a `Permissions-Policy` that turns off camera, microphone and geolocation, and the Content Security Policy of the page.

#### Scenario: Any answer
- **WHEN** the server answers the page, a script, a download, `/health` or an unknown address
- **THEN** all four headers are present

### Requirement: Content Security Policy
The policy SHALL allow scripts, workers, styles, fonts and the manifest only from the site itself, with no inline script, inline style or `eval`; images from the site and `data:`; connections to the site, its own WebSocket and `https://api.ipify.org`; frames only of the site (`frame-src 'self'`), for downloads. It SHALL forbid embedding the page, a `base` element, plugins, and forms to other sites. Hosts of the analytics service SHALL be allowed only when analytics is on.

#### Scenario: Injected script
- **WHEN** text from a peer contains `<script>` or an event attribute and reaches the markup by mistake
- **THEN** the browser refuses to run it

#### Scenario: Normal use
- **WHEN** a user hosts, connects, sends and downloads files with analytics on
- **THEN** the browser reports no violation of the policy

#### Scenario: Page in a frame
- **WHEN** another site embeds the page in a frame
- **THEN** the browser does not show it

### Requirement: Signaling and health unchanged
The endpoints `/ws` and `/health` SHALL behave as `signaling` and `server-health` specify. The new routes and headers SHALL NOT change their status codes, bodies, origin check, limits or cache headers.

#### Scenario: Foreign origin
- **WHEN** a WebSocket request from another origin arrives at `/ws`
- **THEN** it is still answered with 403

#### Scenario: Long session
- **WHEN** a client keeps its WebSocket open for longer than any time limit of the web server
- **THEN** the connection stays open

### Requirement: Link preview
The page SHALL carry a title, a description and preview data with an absolute image address, so that a share link sent through a messenger shows the name Drop, one sentence and an image. The preview SHALL NOT contain the code.

#### Scenario: Link in a messenger
- **WHEN** a messenger fetches `/?c=4821` to build a preview
- **THEN** it finds title, description and image, and no `4821` in any of them
