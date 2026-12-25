// Package build holds the identifier of the running build.
package build

// Version identifies the build. It is set at link time with
// -ldflags "-X drop/internal/build.Version=<id>".
var Version = "dev"
