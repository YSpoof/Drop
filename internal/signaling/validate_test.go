package signaling

import (
	"strings"
	"testing"
)

func validHello() Hello {
	return Hello{V: 2, Kind: KindCLI, Version: "dev", DeviceID: "device-1", Name: "Laptop"}
}

// The accepted cases cover the scenario "Supported client"; the rejected ones
// cover "Client of another protocol version" and "Invalid device identifier".
func TestHelloAcceptance(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Hello)
		ok   bool
	}{
		{"supported cli client", func(*Hello) {}, true},
		{"web client", func(h *Hello) { h.Kind = KindWeb }, true},
		{"desktop client", func(h *Hello) { h.Kind = KindDesktop }, true},
		{"device identifier of 1 character", func(h *Hello) { h.DeviceID = "a" }, true},
		{"device identifier of every class", func(h *Hello) { h.DeviceID = "aZ09_-" }, true},
		{"device identifier of 64 characters", func(h *Hello) { h.DeviceID = strings.Repeat("a", 64) }, true},
		{"protocol version 3", func(h *Hello) { h.V = 3 }, false},
		{"no protocol version", func(h *Hello) { h.V = 0 }, false},
		{"unknown kind", func(h *Hello) { h.Kind = "toaster" }, false},
		{"no kind", func(h *Hello) { h.Kind = "" }, false},
		{"empty device identifier", func(h *Hello) { h.DeviceID = "" }, false},
		{"device identifier of 65 characters", func(h *Hello) { h.DeviceID = strings.Repeat("a", 65) }, false},
		{"scenario Invalid device identifier", func(h *Hello) { h.DeviceID = strings.Repeat("a", 80) }, false},
		{"device identifier with a space", func(h *Hello) { h.DeviceID = "a b" }, false},
		{"device identifier with a final line break", func(h *Hello) { h.DeviceID = "a\n" }, false},
		{"device identifier outside ASCII", func(h *Hello) { h.DeviceID = "é" }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := validHello()
			tt.edit(&h)
			got, err := h.Normalize()
			if (err == nil) != tt.ok {
				t.Fatalf("Normalize error = %v, want ok %v", err, tt.ok)
			}
			if tt.ok && got != h {
				t.Errorf("Normalize = %+v, want %+v", got, h)
			}
		})
	}
}

func TestHelloName(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"scenario Name with control characters", "Ana\x1b[31m\r\nPC", "Ana[31mPC"},
		{"C1 control", "a\u0085b\u009bc", "abc"},
		{"bidirectional override", "gpj.\u202eexe", "gpj.exe"},
		{"every bidirectional character", "a\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069b", "ab"},
		{"zero-width joiner emoji kept", "\U0001f469\u200d\U0001f4bb PC", "\U0001f469\u200d\U0001f4bb PC"},
		{"zero-width non-joiner kept", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"},
		{"trimmed", "  \u00a0Ana  ", "Ana"},
		{"control characters removed before trimming", " \x00 Ana \x07 ", "Ana"},
		{"cut to 40 characters", strings.Repeat("é", 41), strings.Repeat("é", 40)},
		{"40 characters kept", strings.Repeat("🙂", 40), strings.Repeat("🙂", 40)},
		{"empty", "", "Drop"},
		{"only spaces and controls", " \t\u202e\n ", "Drop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := validHello()
			h.Name = tt.in
			got, err := h.Normalize()
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != tt.want {
				t.Errorf("Name = %q, want %q", got.Name, tt.want)
			}
		})
	}
}

func TestHelloPublicIPv4(t *testing.T) {
	tests := []struct {
		name, in string
		kept     bool
	}{
		{"public", "203.0.113.7", true},
		{"public below CGNAT", "100.63.255.255", true},
		{"public above CGNAT", "100.128.0.0", true},
		{"scenario Private address reported", "192.168.0.10", false},
		{"private 10/8", "10.1.2.3", false},
		{"private 172.16/12", "172.31.0.1", false},
		{"loopback", "127.0.0.1", false},
		{"link-local", "169.254.10.1", false},
		{"first CGNAT", "100.64.0.0", false},
		{"last CGNAT", "100.127.255.255", false},
		{"multicast", "239.1.2.3", false},
		{"link-local multicast", "224.0.0.1", false},
		{"unspecified", "0.0.0.0", false},
		{"broadcast", "255.255.255.255", false},
		{"IPv6", "2001:db8::1", false},
		{"IPv4-mapped IPv6", "::ffff:203.0.113.7", false},
		{"with port", "203.0.113.7:80", false},
		{"not an address", "example.org", false},
		{"absent", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := validHello()
			h.PublicIPv4 = tt.in
			got, err := h.Normalize()
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if tt.kept {
				want = tt.in
			}
			if got.PublicIPv4 != want {
				t.Errorf("PublicIPv4 = %q, want %q", got.PublicIPv4, want)
			}
		})
	}
}

func TestValidCode(t *testing.T) {
	tests := []struct {
		code string
		want bool
	}{
		{"0000", true},
		{"9999", true},
		{"0482", true},
		{"", false},
		{"123", false},
		{"12345", false},
		{"12a4", false},
		{" 123", false},
		{"+123", false},
		{"123\n", false},
		{"١٢", false},
	}
	for _, tt := range tests {
		if got := ValidCode(tt.code); got != tt.want {
			t.Errorf("ValidCode(%q) = %v, want %v", tt.code, got, tt.want)
		}
	}
}
