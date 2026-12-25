package signaling

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
)

const (
	maxNameRunes = 40
	defaultName  = "Drop"
)

var (
	deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	// cgnat is the shared address space of RFC 6598.
	cgnat = netip.MustParsePrefix("100.64.0.0/10")
)

// Normalize checks a hello and returns it with a cleaned name and with
// PublicIPv4 emptied unless it is a public IPv4 address. It fails when the
// protocol version, the kind or the device identifier is invalid.
func (h Hello) Normalize() (Hello, error) {
	if h.V != ProtocolVersion {
		return Hello{}, fmt.Errorf("signaling: unsupported protocol version %d", h.V)
	}
	switch h.Kind {
	case KindWeb, KindCLI, KindDesktop:
	default:
		return Hello{}, errors.New("signaling: invalid client kind")
	}
	if !deviceIDPattern.MatchString(h.DeviceID) {
		return Hello{}, errors.New("signaling: invalid device identifier")
	}
	h.Name = cleanName(h.Name)
	h.PublicIPv4 = publicIPv4(h.PublicIPv4)
	return h, nil
}

// ValidCode reports whether s has the form of a pairing code.
func ValidCode(s string) bool {
	return len(s) == CodeLength && strings.Trim(s, "0123456789") == ""
}

// cleanName removes control characters, which could disturb a terminal, and
// bidirectional formatting characters, which could reorder the surrounding
// text. Then it trims and shortens the name. Other format characters stay:
// joined emoji and Persian text need them.
func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Bidi_Control) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > maxNameRunes {
		name = string(runes[:maxNameRunes])
	}
	if name == "" {
		return defaultName
	}
	return name
}

// publicIPv4 returns s when it is a public IPv4 address, and "" otherwise.
func publicIPv4(s string) string {
	addr, err := netip.ParseAddr(s)
	// IsGlobalUnicast excludes loopback, link-local, multicast, unspecified
	// and broadcast addresses.
	if err != nil || !addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() || cgnat.Contains(addr) {
		return ""
	}
	return s
}
