// Package publicip asks a web service for the public IPv4 address of this
// device, which the signaling server uses to tell peers on the same network.
package publicip

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Service is the address of the service that native clients ask.
const Service = "https://api.ipify.org"

// limit is how long Lookup waits for the service.
const limit = 3 * time.Second

// Lookup returns the public IPv4 address that the service at url reports, or
// "" when no valid answer arrives within 3 seconds or before ctx ends.
func Lookup(ctx context.Context, url string) string {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	// A kept connection would be dead after a change of network, which is when
	// the next lookup matters.
	request.Close = true
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	// The longest IPv4 address has 15 characters.
	body, err := io.ReadAll(io.LimitReader(response.Body, 64))
	if err != nil {
		return ""
	}
	address, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil || !address.Is4() {
		return ""
	}
	return address.String()
}
