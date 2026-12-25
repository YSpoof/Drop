package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"drop/internal/build"
)

const (
	// DefaultServerURL is the signaling server address without DROP_WS_URL.
	DefaultServerURL = "wss://drop.lzart.com.br/ws"
	serverVariable   = "DROP_WS_URL"
)

// Server is the signaling server of a run.
type Server struct {
	// URL is the signaling address to connect to.
	URL string
	// origin is the web address of the same server.
	origin string
}

// ParseServer returns the server of DROP_WS_URL, or the default server when the
// variable is empty. It fails unless the address has the scheme ws or wss and a
// host. A nil getenv reads the environment.
func ParseServer(getenv func(string) string) (Server, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	address := cmp.Or(getenv(serverVariable), DefaultServerURL)
	u, err := url.Parse(address)
	if err != nil {
		return Server{}, fmt.Errorf("config: %s: %w", serverVariable, err)
	}
	var scheme, defaultPort string
	switch u.Scheme {
	case "ws":
		scheme, defaultPort = "http", "80"
	case "wss":
		scheme, defaultPort = "https", "443"
	default:
		return Server{}, errors.New("config: " + serverVariable + " is not a ws or wss address")
	}
	if u.Hostname() == "" {
		return Server{}, errors.New("config: " + serverVariable + " has no host")
	}
	host := u.Host
	if port := u.Port(); port == "" || port == defaultPort {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return Server{URL: address, origin: scheme + "://" + host}, nil
}

// Origin returns the web address of the server, such as "https://drop.example".
func (s Server) Origin() string { return s.origin }

// ShareLink returns the link that opens the join screen of the web app for code.
func (s Server) ShareLink(code string) string {
	return s.origin + "/?c=" + code
}

// DownloadLink returns the address of the newest command-line client for the
// operating system goos, a value like runtime.GOOS.
func (s Server) DownloadLink(goos string) string {
	return s.downloadLink("Drop-cli", goos)
}

// AppDownloadLink is DownloadLink for the desktop app.
func (s Server) AppDownloadLink(goos string) string {
	return s.downloadLink("Drop", goos)
}

// downloadLink returns the address of the file of program for goos.
func (s Server) downloadLink(program, goos string) string {
	suffix := "-linux_x64"
	if goos == "windows" {
		suffix = "-win_x64.exe"
	}
	return s.origin + "/downloads/" + program + suffix
}

// UpdateAvailable reports whether announced, the client release number of the
// server's welcome, is newer than this program.
func UpdateAvailable(announced int) bool {
	return announced > build.ClientVersion
}
