// Package build holds the identifier of the running build.
package build

// Version identifies the build. It is set at link time with
// -ldflags "-X drop/internal/build.Version=<id>".
var Version = "dev"

// ClientVersion numbers the releases of the native clients (CLI and desktop).
// Raise it by one when a change should make installed clients show an update
// notice. The server announces its value in the signaling welcome.
const ClientVersion = 1
